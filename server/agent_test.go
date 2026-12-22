package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/AgoraIO/agora-agents-go/v3/core"
)

type recordedRequest struct {
	Method  string
	Path    string
	Feature string
	Body    map[string]interface{}
}

// platformStub is a local Platform API stub. The real SDK sends to it through
// AGORA_AGENTS_V3_BASE_URL, so the tests see the exact v3 wire requests.
type platformStub struct {
	mu       sync.Mutex
	requests []recordedRequest
}

func newPlatformStub(t *testing.T) *platformStub {
	t.Helper()
	stub := &platformStub{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := recordedRequest{Method: r.Method, Path: r.URL.Path, Feature: r.Header.Get("agora-feature")}
		_ = json.NewDecoder(r.Body).Decode(&rec.Body)
		stub.mu.Lock()
		stub.requests = append(stub.requests, rec)
		stub.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, ":stop") {
			if strings.Contains(r.URL.Path, "/gone:") {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"reason":"TaskNotRunning"}`))
				return
			}
			_, _ = w.Write([]byte(`{"agent_session_id":"sess-1","status":"stopping","create_ts":1,"stop_ts":null,"failure":null}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"agent_session_id":"sess-1","status":"starting","create_ts":1}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("AGORA_AGENTS_V3_BASE_URL", server.URL)
	return stub
}

func setAgoraEnv(t *testing.T) {
	t.Helper()
	t.Setenv("AGORA_APP_ID", strings.Repeat("a", 32))
	t.Setenv("AGORA_APP_CERTIFICATE", strings.Repeat("b", 32))
}

func setSonioxEnv(t *testing.T) {
	t.Helper()
	t.Setenv("SONIOX_API_KEY", "soniox-key")
	t.Setenv("SONIOX_VOICE", "")
	t.Setenv("SONIOX_MODEL", "")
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

// startFromEnv starts an agent from a service built by newAgentService and
// returns the recorded ephemeral session request.
func startFromEnv(t *testing.T) recordedRequest {
	t.Helper()
	stub := newPlatformStub(t)
	setAgoraEnv(t)
	svc, err := newAgentService()
	if err != nil {
		t.Fatalf("newAgentService: %v", err)
	}
	result, err := svc.start("room-1", 1234, 5678)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if result.AgentID != "sess-1" || result.ChannelName != "room-1" {
		t.Fatalf("unexpected start result: %+v", result)
	}
	if len(stub.requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(stub.requests))
	}
	return stub.requests[0]
}

func pipelineOf(t *testing.T, req recordedRequest) map[string]interface{} {
	t.Helper()
	agent, _ := req.Body["agent"].(map[string]interface{})
	pipeline, _ := agent["pipeline"].(map[string]interface{})
	if pipeline == nil {
		t.Fatalf("missing agent.pipeline in body: %v", req.Body)
	}
	return pipeline
}

func TestStartSendsSonioxOmnioEphemeralSession(t *testing.T) {
	setSonioxEnv(t)
	req := startFromEnv(t)

	if req.Method != http.MethodPost || !strings.HasSuffix(req.Path, "/v1/projects/"+strings.Repeat("a", 32)+"/sessions/ephemeral") {
		t.Fatalf("expected POST .../sessions/ephemeral, got %s %s", req.Method, req.Path)
	}
	// SonioxOmnio is early access: the SDK adds the feature header.
	if req.Feature != "avatar-actions" {
		t.Fatalf("expected agora-feature avatar-actions, got %q", req.Feature)
	}

	agent, _ := req.Body["agent"].(map[string]interface{})
	if agent["instructions"] != emmaPrompt {
		t.Fatalf("expected the prompt as agent.instructions, got %v", agent["instructions"])
	}
	greeting, _ := agent["greeting"].(map[string]interface{})
	if greeting["text"] != defaultGreeting {
		t.Fatalf("unexpected greeting: %v", agent["greeting"])
	}

	pipeline := pipelineOf(t, req)
	if pipeline["mode"] != "realtime" {
		t.Fatalf("expected realtime pipeline, got %v", pipeline["mode"])
	}
	for _, k := range []string{"llm", "tts", "stt"} {
		if _, ok := pipeline[k]; ok {
			t.Fatalf("did not expect %s in a speech-to-speech pipeline", k)
		}
	}
	mllm, _ := pipeline["mllm"].(map[string]interface{})
	for k, want := range map[string]string{
		"vendor": "soniox",
		"url":    "wss://interactions-rt.soniox.com/v1/interactions-websocket",
	} {
		if mllm[k] != want {
			t.Fatalf("mllm.%s = %v, want %q", k, mllm[k], want)
		}
	}
	credential, _ := mllm["credential"].(map[string]interface{})
	fields, _ := credential["fields"].(map[string]interface{})
	if credential["mode"] != "byok" || fields["api_key"] != "soniox-key" {
		t.Fatalf("unexpected mllm.credential: %v", mllm["credential"])
	}
	params, _ := mllm["params"].(map[string]interface{})
	if params["voice"] != "Emma" {
		t.Fatalf("unexpected mllm.params voice: %v", params)
	}
	if mllm["model"] != "omnio-v1" && params["model"] != "omnio-v1" {
		t.Fatalf("expected the default omnio-v1 model, got mllm=%v", mllm)
	}
	// Omnio decides the end of each turn itself.
	if _, ok := pipeline["turn_detection"]; ok {
		t.Fatalf("did not expect turn_detection for Soniox Omnio: %v", pipeline["turn_detection"])
	}

	lifecycle, _ := req.Body["lifecycle"].(map[string]interface{})
	if lifecycle["idle_timeout_ms"] != float64(30000) || lifecycle["max_duration_ms"] != float64(3600000) {
		t.Fatalf("unexpected lifecycle: %v", lifecycle)
	}
	transport, _ := req.Body["transport"].(map[string]interface{})
	if transport["type"] != "rtc" || transport["channel"] != "room-1" || transport["uid"] != "1234" || transport["audio_scenario"] != "chorus" {
		t.Fatalf("unexpected transport: %v", transport)
	}
	if uids, _ := transport["subscribe_uids"].([]interface{}); len(uids) != 1 || uids[0] != "5678" {
		t.Fatalf("unexpected subscribe_uids: %v", transport["subscribe_uids"])
	}

	// v2-only fields must not reach the v3 API.
	raw, _ := json.Marshal(req.Body)
	for _, field := range []string{"enable_rtm", "data_channel", "enable_metrics", "enable_error_message", "enable_string_uid", "expires_in", "advanced_features", "properties"} {
		if strings.Contains(string(raw), `"`+field+`"`) {
			t.Fatalf("unexpected v2 field %q in v3 body: %s", field, raw)
		}
	}
}

func TestStopHandleThenSessionIDUseV3StopRoute(t *testing.T) {
	stub := newPlatformStub(t)
	setAgoraEnv(t)
	setSonioxEnv(t)
	svc, err := newAgentService()
	if err != nil {
		t.Fatalf("newAgentService: %v", err)
	}
	if _, err := svc.start("room-1", 1234, 5678); err != nil {
		t.Fatalf("start: %v", err)
	}
	// In-memory handle.
	if err := svc.stop("sess-1"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	// No handle (for example after a restart): stop by session ID.
	if err := svc.stop("sess-2"); err != nil {
		t.Fatalf("stop by ID: %v", err)
	}
	// Already stopped: 409 TaskNotRunning is treated as success.
	if err := svc.stop("gone"); err != nil {
		t.Fatalf("stop of a stopped session: %v", err)
	}
	want := []string{"sess-1:stop", "sess-2:stop", "gone:stop"}
	if len(stub.requests) != 1+len(want) {
		t.Fatalf("expected %d requests, got %d", 1+len(want), len(stub.requests))
	}
	for i, suffix := range want {
		req := stub.requests[i+1]
		if req.Method != http.MethodPost || !strings.HasSuffix(req.Path, "/sessions/"+suffix) {
			t.Fatalf("request %d: expected POST .../sessions/%s, got %s %s", i+1, suffix, req.Method, req.Path)
		}
	}
}

func TestSessionAlreadyStopped(t *testing.T) {
	apiError := func(status int, body string) error {
		return core.NewAPIError(status, http.Header{}, errors.New(body))
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"not found", apiError(http.StatusNotFound, `{"reason":"TaskNotFound"}`), true},
		{"not running", apiError(http.StatusConflict, `{"reason":"TaskNotRunning"}`), true},
		{"stopping", apiError(http.StatusConflict, `{"reason":"TaskConflict"}`), true},
		{"other conflict", apiError(http.StatusConflict, `{"reason":"IdempotencyKeyConflict"}`), false},
		{"server error", apiError(http.StatusInternalServerError, `{"reason":"InternalError"}`), false},
		{"transport error", errors.New("connection reset"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		if got := sessionAlreadyStopped(tc.err); got != tc.want {
			t.Errorf("%s: sessionAlreadyStopped = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestV3SessionStopperReportsRealFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"reason":"InternalError"}`))
	}))
	defer server.Close()
	t.Setenv("AGORA_AGENTS_V3_BASE_URL", server.URL)
	setAgoraEnv(t)
	setSonioxEnv(t)
	svc, err := newAgentService()
	if err != nil {
		t.Fatalf("newAgentService: %v", err)
	}
	if err := svc.stopClient.Stop(context.Background(), "sess-1"); err == nil {
		t.Fatal("expected a 500 stop failure to be returned")
	}
}

func TestStartRejectsValuesOverV3Limits(t *testing.T) {
	svc := &agentService{sessions: map[string]sessionStopper{}}
	long := strings.Repeat("c", 65)
	cases := []struct {
		channel           string
		agentUID, userUID int
		want              string
	}{
		{long, 1, 2, errChannelNameTooLong},
		{"room", maxRTCUID + 1, 2, errAgentUIDTooLarge},
		{"room", 1, maxRTCUID + 1, errUserUIDTooLarge},
	}
	for _, tc := range cases {
		if _, err := svc.start(tc.channel, tc.agentUID, tc.userUID); err == nil || err.Error() != tc.want {
			t.Fatalf("expected %q, got %v", tc.want, err)
		}
		if !isValidationError(tc.want) {
			t.Fatalf("%q must map to HTTP 400", tc.want)
		}
	}
	if _, err := svc.generateConfig(long, 1); err == nil || err.Error() != errChannelTooLong {
		t.Fatalf("expected %q, got %v", errChannelTooLong, err)
	}
	if _, err := svc.generateConfig("room", maxRTCUID+1); err == nil || err.Error() != errUIDTooLarge {
		t.Fatalf("expected %q, got %v", errUIDTooLarge, err)
	}
}
