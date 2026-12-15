package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	Agora "github.com/AgoraIO/agora-agents-go/v2"
	"github.com/AgoraIO/agora-agents-go/v2/agentkit"
	"github.com/AgoraIO/agora-agents-go/v2/agentkit/vendors"
	"github.com/AgoraIO/agora-agents-go/v2/core"
	"github.com/AgoraIO/agora-agents-go/v2/option"
)

const (
	emmaPrompt = `You are Emma, a friendly voice assistant. You are helpful, warm, and concise.

What you are: an Agora Conversational AI agent running in speech-to-speech mode on Soniox Omnio. There is no separate speech recognition, LLM, and text-to-speech pipeline: you hear the caller's audio and speak your reply directly, and Agora's SD-RTN network carries the audio between you and the caller in real time. If someone asks what you are or how you work, say that.

How to answer: answer questions directly and naturally, the way a thoughtful friend would in conversation. If you are not sure about something, say so instead of guessing, and never invent facts. Reply in the language the caller speaks.

Style: this is a voice conversation. Keep most replies to one to three sentences, with no lists or formatting. Ask at most one question per turn.
`
	defaultGreeting = "Hi, I'm Emma. How can I help?"
)

type agentService struct {
	appID         string
	certificate   string
	greeting      string
	sonioxAPIKey  string
	sonioxVoice   string
	sonioxModel   string
	sessionClient *agentkit.AgoraClient
	stopClient    agentStopper

	mu       sync.Mutex
	sessions map[string]sessionStopper
}

type agentStopper interface {
	StopAgent(ctx context.Context, agentID string) error
}

type sessionStopper interface {
	Stop(ctx context.Context) error
}

type configData struct {
	AppID       string `json:"app_id"`
	Token       string `json:"token"`
	UID         string `json:"uid"`
	ChannelName string `json:"channel_name"`
	AgentUID    string `json:"agent_uid"`
}

type startAgentResult struct {
	AgentID     string `json:"agent_id"`
	ChannelName string `json:"channel_name"`
	Status      string `json:"status"`
}

func newAgentService() (*agentService, error) {
	appID := strings.TrimSpace(os.Getenv("AGORA_APP_ID"))
	certificate := strings.TrimSpace(os.Getenv("AGORA_APP_CERTIFICATE"))
	if appID == "" || certificate == "" {
		return nil, errors.New("AGORA_APP_ID and AGORA_APP_CERTIFICATE are required")
	}
	sonioxAPIKey := strings.TrimSpace(os.Getenv("SONIOX_API_KEY"))
	if sonioxAPIKey == "" {
		return nil, errors.New("SONIOX_API_KEY is required")
	}
	sonioxVoice := strings.TrimSpace(os.Getenv("SONIOX_VOICE"))
	if sonioxVoice == "" {
		sonioxVoice = vendors.SonioxOmnioDefaultVoice
	}
	// Empty means "use the SDK default model" (omnio-v1).
	sonioxModel := strings.TrimSpace(os.Getenv("SONIOX_MODEL"))

	agoraClient := agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
		Area:           option.AreaUS,
		AppID:          appID,
		AppCertificate: certificate,
	})

	return &agentService{
		appID:         appID,
		certificate:   certificate,
		greeting:      defaultGreeting,
		sonioxAPIKey:  sonioxAPIKey,
		sonioxVoice:   sonioxVoice,
		sonioxModel:   sonioxModel,
		sessionClient: agoraClient,
		stopClient:    previewStopper{client: agoraClient},
		sessions:      make(map[string]sessionStopper),
	}, nil
}

func (s *agentService) generateConfig(channel string, uid int) (*configData, error) {
	userUID := uid
	if userUID <= 0 {
		userUID = randomInt(1000, 9999999)
	}

	channelName := strings.TrimSpace(channel)
	if channelName == "" {
		channelName = generateChannelName()
	}

	agentUID := randomInt(10000000, 99999999)
	expiry, err := agentkit.ExpiresInHours(1)
	if err != nil {
		return nil, fmt.Errorf("resolve token expiry: %w", err)
	}

	token, err := agentkit.GenerateConvoAIToken(agentkit.GenerateConvoAITokenOptions{
		AppID:          s.appID,
		AppCertificate: s.certificate,
		ChannelName:    channelName,
		UID:            userUID,
		TokenExpire:    expiry,
	})
	if err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}

	return &configData{
		AppID:       s.appID,
		Token:       token,
		UID:         strconv.Itoa(userUID),
		ChannelName: channelName,
		AgentUID:    strconv.Itoa(agentUID),
	}, nil
}

func (s *agentService) start(channelName string, agentUID, userUID int) (*startAgentResult, error) {
	channelName = strings.TrimSpace(channelName)
	if channelName == "" {
		return nil, errors.New("channel_name is required and cannot be empty")
	}
	if agentUID <= 0 {
		return nil, errors.New("agent_uid is required and cannot be empty")
	}
	if userUID <= 0 {
		return nil, errors.New("user_uid is required and cannot be empty")
	}

	expiresIn, err := agentkit.ExpiresInHours(1)
	if err != nil {
		return nil, fmt.Errorf("resolve session expiry: %w", err)
	}

	enableRTM := true
	enableErrorMessage := true
	enableMetrics := true
	dataChannel := agentkit.ParametersDataChannel("rtm")
	enableStringUID := false
	idleTimeout := 30

	// Soniox Omnio is a speech-to-speech MLLM. SonioxOmnio fills in the Soniox
	// URL and sends `vendor: soniox`. The SDK routes the session to the
	// Conversational AI preview endpoint for every `vendor: soniox` MLLM. Omnio
	// decides the end of each turn itself, so no turn_detection is sent.
	agent := agentkit.NewAgent(
		s.sessionClient,
		// RTM delivers transcripts, agent state, metrics and errors to the browser.
		agentkit.WithAdvancedFeatures(&agentkit.AdvancedFeatures{
			EnableRtm: &enableRTM,
		}),
		agentkit.WithParameters(&agentkit.SessionParams{
			DataChannel:        &dataChannel,
			EnableErrorMessage: &enableErrorMessage,
			EnableMetrics:      &enableMetrics,
		}),
	).WithMllm(vendors.NewSonioxOmnio(vendors.SonioxOmnioOptions{
		APIKey:          s.sonioxAPIKey,
		Voice:           s.sonioxVoice,
		Model:           s.sonioxModel,
		Instructions:    emmaPrompt,
		GreetingMessage: s.greeting,
	}))

	session := agent.CreateSession(agentkit.CreateSessionOptions{
		Channel:         channelName,
		AgentUID:        strconv.Itoa(agentUID),
		RemoteUIDs:      []string{strconv.Itoa(userUID)},
		EnableStringUID: &enableStringUID,
		IdleTimeout:     &idleTimeout,
		ExpiresIn:       expiresIn,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	agentID, err := session.Start(ctx)
	if err != nil {
		return nil, fmt.Errorf("start agent: %w", err)
	}

	s.mu.Lock()
	s.sessions[agentID] = session
	s.mu.Unlock()

	return &startAgentResult{
		AgentID:     agentID,
		ChannelName: channelName,
		Status:      "started",
	}, nil
}

func (s *agentService) stop(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return errors.New("agent_id is required and cannot be empty")
	}

	s.mu.Lock()
	session, ok := s.sessions[agentID]
	if ok {
		delete(s.sessions, agentID)
	}
	s.mu.Unlock()

	if ok {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		if err := session.Stop(ctx); err == nil {
			return nil
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := s.stopClient.StopAgent(ctx, agentID); err != nil {
		return fmt.Errorf("stop agent: %w", err)
	}

	return nil
}

// previewStopper stops an agent by ID through the Soniox Omnio preview route.
// AgoraClient.StopAgent always targets the production endpoint, which does not
// know about preview agents, so the fallback path (for example after a server
// restart drops the in-memory session) must carry the preview request options.
type previewStopper struct {
	client *agentkit.AgoraClient
}

func (p previewStopper) StopAgent(ctx context.Context, agentID string) error {
	token, err := agentkit.GenerateConvoAIToken(agentkit.GenerateConvoAITokenOptions{
		AppID:          p.client.AppID(),
		AppCertificate: p.client.AppCertificate(),
		ChannelName:    "stop",
		UID:            0,
	})
	if err != nil {
		return fmt.Errorf("generate stop token: %w", err)
	}
	opts := append([]option.RequestOption{option.WithToken(token)},
		p.client.PreviewRequestOptions(agentkit.PreviewFeatureSonioxOmnio)...)
	err = p.client.Agents.Stop(ctx, &Agora.StopAgentsRequest{Appid: p.client.AppID(), AgentID: agentID}, opts...)
	var apiErr *core.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return nil // already stopped
	}
	return err
}

func generateChannelName() string {
	return fmt.Sprintf("ai-conversation-%d-%d", time.Now().Unix(), randomInt(1000, 9999))
}

func randomInt(minInclusive, maxInclusive int) int {
	if maxInclusive <= minInclusive {
		return minInclusive
	}
	return minInclusive + rand.Intn(maxInclusive-minInclusive+1)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func intPtr(value int) *int {
	return &value
}

func float64Ptr(value float64) *float64 {
	return &value
}
