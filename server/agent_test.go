package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/AgoraIO/agora-agents-go/v2/agentkit"
	"github.com/AgoraIO/agora-agents-go/v2/option"
)

type recordedRequest struct {
	Method  string
	URL     string
	Feature string
	Body    map[string]interface{}
}

// recordingHTTPClient captures requests (after the SDK's preview gate wrapper
// has set its header) and replies with a canned JSON body.
type recordingHTTPClient struct {
	mu       sync.Mutex
	requests []recordedRequest
	status   int
	response string
}

func (c *recordingHTTPClient) Do(req *http.Request) (*http.Response, error) {
	rec := recordedRequest{
		Method:  req.Method,
		URL:     req.URL.String(),
		Feature: req.Header.Get(agentkit.PreviewFeatureHeader),
	}
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &rec.Body)
		}
	}
	c.mu.Lock()
	c.requests = append(c.requests, rec)
	c.mu.Unlock()

	status := c.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(c.response)),
		Request:    req,
	}, nil
}

func newTestClient(httpClient *recordingHTTPClient) *agentkit.AgoraClient {
	return agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
		Area:           option.AreaUS,
		AppID:          strings.Repeat("a", 32),
		AppCertificate: strings.Repeat("b", 32),
		HTTPClient:     httpClient,
	})
}

func setAgoraEnv(t *testing.T) {
	t.Helper()
	t.Setenv("AGORA_APP_ID", strings.Repeat("a", 32))
	t.Setenv("AGORA_APP_CERTIFICATE", strings.Repeat("b", 32))
}

func TestNewAgentServiceRequiresSonioxKey(t *testing.T) {
	setAgoraEnv(t)
	t.Setenv("SONIOX_API_KEY", "")
	_, err := newAgentService()
	if err == nil || !strings.Contains(err.Error(), "SONIOX_API_KEY") {
		t.Fatalf("expected Soniox env error, got %v", err)
	}

	// Voice and model are optional. Voice defaults to Emma; an empty model
	// leaves the SDK default (omnio-v1) in place.
	t.Setenv("SONIOX_API_KEY", "key-1")
	t.Setenv("SONIOX_VOICE", "")
	t.Setenv("SONIOX_MODEL", "")
	svc, err := newAgentService()
	if err != nil {
		t.Fatalf("expected success with key set, got %v", err)
	}
	if svc.sonioxAPIKey != "key-1" || svc.sonioxVoice != "Emma" || svc.sonioxModel != "" {
		t.Fatalf("soniox settings not captured: %+v", svc)
	}

	t.Setenv("SONIOX_VOICE", "Custom")
	t.Setenv("SONIOX_MODEL", "omnio-custom")
	svc, err = newAgentService()
	if err != nil {
		t.Fatalf("newAgentService: %v", err)
	}
	if svc.sonioxVoice != "Custom" || svc.sonioxModel != "omnio-custom" {
		t.Fatalf("soniox overrides not captured: %+v", svc)
	}
}

func TestStartSendsSonioxOmnioMllmToPreviewEndpoint(t *testing.T) {
	httpClient := &recordingHTTPClient{response: `{"agent_id":"agent-xyz","create_ts":1,"status":"RUNNING"}`}
	svc := &agentService{
		appID:         strings.Repeat("a", 32),
		certificate:   strings.Repeat("b", 32),
		greeting:      "hello there",
		sonioxAPIKey:  "soniox-key",
		sonioxVoice:   "Emma",
		sonioxModel:   "",
		sessionClient: newTestClient(httpClient),
		sessions:      map[string]sessionStopper{},
	}

	result, err := svc.start("room-1", 1234, 5678)
	if err != nil {
		t.Fatalf("start returned error: %v", err)
	}
	if result.AgentID != "agent-xyz" {
		t.Fatalf("unexpected agent id %q", result.AgentID)
	}
	if len(httpClient.requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(httpClient.requests))
	}
	req := httpClient.requests[0]
	if !strings.HasPrefix(req.URL, agentkit.PreviewAPIBaseURL) {
		t.Fatalf("expected preview base URL, got %s", req.URL)
	}
	if !strings.HasSuffix(req.URL, "/join") {
		t.Fatalf("expected join URL, got %s", req.URL)
	}
	if req.Feature != agentkit.PreviewFeatureSonioxOmnio {
		t.Fatalf("expected agora-feature %q, got %q", agentkit.PreviewFeatureSonioxOmnio, req.Feature)
	}

	props, _ := req.Body["properties"].(map[string]interface{})
	if props == nil {
		t.Fatalf("missing properties in body: %v", req.Body)
	}
	for _, k := range []string{"llm", "tts", "asr"} {
		if _, ok := props[k]; ok {
			t.Fatalf("did not expect %s block in MLLM session", k)
		}
	}
	mllm, _ := props["mllm"].(map[string]interface{})
	if mllm == nil {
		t.Fatalf("missing mllm block: %v", props)
	}
	for k, want := range map[string]string{
		"vendor":           "soniox",
		"url":              "wss://interactions-rt.soniox.com/v1/interactions-websocket",
		"api_key":          "soniox-key",
		"greeting_message": "hello there",
	} {
		if mllm[k] != want {
			t.Fatalf("mllm.%s = %v, want %q", k, mllm[k], want)
		}
	}
	params, _ := mllm["params"].(map[string]interface{})
	if params["model"] != "omnio-v1" || params["voice"] != "Emma" {
		t.Fatalf("unexpected mllm.params: %v", params)
	}
	for _, k := range []string{"enable", "turn_detection", "input_audio_transcription"} {
		if _, ok := mllm[k]; ok {
			t.Fatalf("did not expect mllm.%s", k)
		}
		if _, ok := params[k]; ok {
			t.Fatalf("did not expect mllm.params.%s", k)
		}
	}
	msgs, _ := mllm["messages"].([]interface{})
	if len(msgs) != 1 {
		t.Fatalf("expected one system message, got %v", mllm["messages"])
	}
	msg, _ := msgs[0].(map[string]interface{})
	if msg["role"] != "system" || msg["content"] != emmaPrompt {
		t.Fatalf("unexpected system message: %v", msg)
	}
	adv, _ := props["advanced_features"].(map[string]interface{})
	if adv["enable_rtm"] != true || adv["enable_mllm"] != true {
		t.Fatalf("unexpected advanced_features: %v", adv)
	}
	pr, _ := props["parameters"].(map[string]interface{})
	if pr["data_channel"] != "rtm" || pr["enable_error_message"] != true || pr["enable_metrics"] != true {
		t.Fatalf("unexpected parameters: %v", pr)
	}
}

func TestPreviewStopperUsesPreviewEndpointAndGate(t *testing.T) {
	httpClient := &recordingHTTPClient{response: `{}`}
	stopper := previewStopper{client: newTestClient(httpClient)}

	if err := stopper.StopAgent(context.Background(), "agent-9"); err != nil {
		t.Fatalf("StopAgent returned error: %v", err)
	}
	if len(httpClient.requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(httpClient.requests))
	}
	req := httpClient.requests[0]
	if !strings.HasPrefix(req.URL, agentkit.PreviewAPIBaseURL) || !strings.HasSuffix(req.URL, "/agents/agent-9/leave") {
		t.Fatalf("unexpected stop URL %s", req.URL)
	}
	if req.Feature != agentkit.PreviewFeatureSonioxOmnio {
		t.Fatalf("expected agora-feature %q, got %q", agentkit.PreviewFeatureSonioxOmnio, req.Feature)
	}
}

func TestPreviewStopperTreatsNotFoundAsStopped(t *testing.T) {
	httpClient := &recordingHTTPClient{status: http.StatusNotFound, response: `{"reason":"NotFound"}`}
	stopper := previewStopper{client: newTestClient(httpClient)}
	if err := stopper.StopAgent(context.Background(), "gone"); err != nil {
		t.Fatalf("expected 404 to be treated as stopped, got %v", err)
	}
}
