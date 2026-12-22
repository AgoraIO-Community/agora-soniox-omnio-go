---
recipe_version: 0.1.0
recipe_status: experimental
recipe_slug: agora-soniox-omnio-go
recipe_name: Agora Soniox Omnio (Go)
extension_points:
  - id: agent.soniox-omnio
    name: Soniox Omnio session (voice, model, prompt, greeting, language)
  - id: api.routes
    name: Go backend routes exposed through Next rewrites
  - id: ui.conversation
    name: pre-call, conversation, transcript, metrics, and microphone UI
  - id: verification.contracts
    name: API, proxy, local Go, and backend verification harnesses
invariants:
  - id: api.browser-paths
    summary: browser code calls /api/* and never the Go backend URL directly
  - id: routing.rewrite-only
    summary: Next rewrites proxy /api/* to Go; no client/app/api route handlers exist
  - id: secrets.server-only
    summary: AGORA_APP_CERTIFICATE and SONIOX_API_KEY stay on the Go server
  - id: uid.concrete-rtm
    summary: RTM login and renewal use concrete non-zero UIDs
  - id: agent.soniox-early-access
    summary: Soniox Omnio runs as an ephemeral session; the SDK adds agora-feature avatar-actions on start, and stop-by-ID uses client.Sessions.Stop with no feature header
  - id: audio.mute-sends-silence
    summary: muting sends silence before releasing the mic so Omnio hears the silence that ends the user's turn
stable_contracts:
  - id: env.required
    summary: AGORA_APP_ID, AGORA_APP_CERTIFICATE and SONIOX_API_KEY are required by the Go server; SONIOX_VOICE (default Emma), SONIOX_MODEL (SDK default omnio-v1) and PORT are optional
  - id: api.config
    summary: GET /api/get_config returns app_id, token, uid, channel_name, and agent_uid
  - id: api.lifecycle
    summary: POST /api/startAgent starts a session and returns its v3 session ID as agent_id; POST /api/stopAgent stops it by agentId
  - id: verification.make
    summary: root Make targets are the canonical setup, dev, build, test, and verification interface
---

# Build a Soniox Omnio voice agent with Agora (Go)

## Goal

Add a voice agent powered by Soniox Omnio to a Go application. Omnio is a speech-to-speech model: it hears the caller and speaks the reply, with no separate STT, LLM or TTS stage. A Go backend issues Agora tokens and starts the agent in an Agora channel through the Agora Go Agent SDK. A browser client joins the same channel over RTC, publishes the microphone, and receives transcripts and agent state over RTM.

This repo is a complete working example: a Gin backend plus a Next.js client. It uses Agora Agents SDK v3; each start is an ephemeral session, and Soniox Omnio is an Early Access provider (`agora-feature: avatar-actions`, added by the SDK). The SDK v2 version of this recipe is on the `v2` branch.

## Stack and prerequisites

- Go 1.23 or newer (`server/go.mod` declares `go 1.23.0`).
- Node.js 22 or newer and pnpm for the example client (`packageManager` is `pnpm@10.23.0`). GNU Make.
- Go SDK: `github.com/AgoraIO/agora-agents-go/v3` v3.0.0. Install it in your own app:

  ```bash
  go get github.com/AgoraIO/agora-agents-go/v3@v3.0.0
  ```

- An Agora project with an App ID, an App Certificate and Conversational AI enabled ([Agora Console](https://console.agora.io/)), entitled to the `avatar-actions` Early Access feature for Soniox Omnio.
- A Soniox API key.

## Quick start

Run the example:

```bash
agora init my-soniox-agent --recipe agora-soniox-omnio-go
cd my-soniox-agent
# add SONIOX_API_KEY to server/.env
make setup
make dev
```

`agora init` writes `server/.env` with the Agora App ID and certificate. Without `agora init`, clone `https://github.com/AgoraIO-Community/agora-soniox-omnio-go`, `cp server/.env.example server/.env`, then run `agora project env write server/.env` (or `agora quickstart env write .`) and fill in the Soniox values.

| Variable | Required | Description |
| -------- | -------- | ----------- |
| `AGORA_APP_ID` | yes | Agora App ID. |
| `AGORA_APP_CERTIFICATE` | yes | Agora App Certificate. Server-side only. |
| `SONIOX_API_KEY` | yes | Soniox API key. Server-side only. |
| `SONIOX_VOICE` | no | Soniox Omnio voice. Defaults to `Emma`. |
| `SONIOX_MODEL` | no | Soniox Omnio model. Unset uses the SDK default, `omnio-v1`. |
| `PORT` | no | Go backend port. Defaults to `8000`. |

The client needs `AGENT_BACKEND_URL` so Next can rewrite `/api/*` to Go; `make dev` sets it to `http://localhost:8000`. Open `http://localhost:3000` and start a conversation.

## Architecture

- [`server/main.go`](../../server/main.go): Gin routes `GET /get_config`, `POST /startAgent`, `POST /stopAgent`, CORS, and `.env` loading.
- [`server/agent.go`](../../server/agent.go): token generation, validation, the Soniox Omnio agent, ephemeral session start and stop, and the stop-by-session-ID fallback.
- [`client/next.config.ts`](../../client/next.config.ts): rewrites `/api/*` to `AGENT_BACKEND_URL`.
- [`client/src/services/api.ts`](../../client/src/services/api.ts): browser calls to `/api/*`.
- [`client/src/components/LandingPage.tsx`](../../client/src/components/LandingPage.tsx): bootstrap, RTM login and token renewal.
- [`client/src/components/ConversationComponent.tsx`](../../client/src/components/ConversationComponent.tsx): RTC join, `AgoraVoiceAI`, transcript, metrics and microphone.

Flow:

1. The browser calls `GET /api/get_config`. Go returns `app_id`, a client token (RTC + RTM only), the user `uid`, a channel name and an `agent_uid`.
2. The browser joins RTC, logs in to RTM with the same token and user UID, subscribes to the channel, and publishes the microphone.
3. The browser calls `POST /api/startAgent`. Go builds the Soniox Omnio agent and starts an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`). The response's `agent_id` is the v3 session ID.
4. The agent joins the channel. Transcripts and agent state reach the browser over RTM.
5. On hangup the browser calls `POST /api/stopAgent` with the `agentId`.

## How the agent is configured

### Generate RTC + RTM tokens

One client token from `GenerateClientToken` carries both RTC and RTM privileges; it cannot call the Conversational AI REST API. The UID must be concrete and non-zero, because RTM login is bound to it. `expiry` is one hour ([`server/agent.go`](../../server/agent.go)):

```go
	// RTC + RTM only: the client joins the channel and reads agent events over RTM,
	// but this token cannot call the Conversational AI REST API.
	token, err := agentkit.GenerateClientToken(agentkit.GenerateClientTokenOptions{
		AppID:          s.appID,
		AppCertificate: s.certificate,
		ChannelName:    channelName,
		UID:            strconv.Itoa(userUID),
		TokenExpire:    expiry,
	})
```

Create the SDK client once at startup:

```go
	// Area is optional. The default uses the global host, https://agents.api.agora.io.
	agoraClient := agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
		AppID:          appID,
		AppCertificate: certificate,
	})
```

### Build and start the agent

The prompt and greeting are set on the agent, not on the MLLM vendor:

```go
func (s *agentService) agent() *agentkit.Agent {
	// SonioxOmnio fills in the Soniox URL and sends `vendor: soniox`. Soniox
	// Omnio is an early access provider: the SDK runs it as an ephemeral session
	// and adds the `agora-feature: avatar-actions` header to the start request.
	// Omnio decides the end of each turn itself, so no turn_detection is sent.
	return agentkit.NewAgent(
		s.sessionClient,
		agentkit.WithInstructions(emmaPrompt),
		agentkit.WithGreeting(s.greeting),
	).WithMllm(vendors.NewSonioxOmnio(vendors.SonioxOmnioOptions{
		APIKey: s.sonioxAPIKey,
		Voice:  s.sonioxVoice,
		Model:  s.sonioxModel,
	}))
}
```

```go
	idleTimeout := 30
	maxDuration := 3600 // hard stop after one hour (seconds)

	// An ephemeral session runs this configuration once without saving it.
	session := s.agent().CreateSession(agentkit.CreateSessionOptions{
		Channel:       channelName,
		AgentUID:      strconv.Itoa(agentUID),
		RemoteUIDs:    []string{strconv.Itoa(userUID)},
		IdleTimeout:   &idleTimeout,
		MaxDuration:   &maxDuration,
		AudioScenario: "chorus", // web client → ultra-low-latency chorus profile
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Start returns the session ID, which /stopAgent needs.
	agentID, err := session.Start(ctx)
```

Keep the returned session ID; the client needs it (as `agent_id`) to stop the session. This repo also keeps the `session` in memory, keyed by that ID. The backend rejects channels over 64 bytes and UIDs over 2147483647 before starting.

### What the SDK does for you

- It sends `vendor: soniox` with the Soniox Omnio URL `wss://interactions-rt.soniox.com/v1/interactions-websocket`. You do not set it.
- `Model` defaults to `omnio-v1` and `Voice` to `Emma`. The demo passes `SONIOX_MODEL` only when it is set.
- It builds a `pipeline.mode: realtime` pipeline with a single `mllm` block and sends the Soniox key as `credential: {mode: byok, fields: {api_key}}`. `Voice` is sent as `mllm.params.voice`.
- It posts the session to `POST /v1/projects/{appid}/sessions/ephemeral` on the global host `https://agents.api.agora.io`. Soniox Omnio is an Early Access provider, so the SDK adds `agora-feature: avatar-actions` to the start request. No headers or extra code are needed. Early Access providers run as ephemeral sessions only; the SDK rejects saving them as reusable agents.
- `WithInstructions` becomes `agent.instructions`, and `WithGreeting` is spoken when the agent joins.
- `IdleTimeout` and `MaxDuration` become `lifecycle.idle_timeout_ms` (30000) and `lifecycle.max_duration_ms` (3600000). The transport is `{type: rtc, channel, uid, subscribe_uids, token}` with `audio_scenario: "chorus"`.

### Turn detection and language

Soniox Omnio decides the end of each turn itself. The SDK sends no `turn_detection`, and there is no option for it. By default Omnio answers in the language the caller speaks. To pin the call to one language, set `SingleLanguage` and `InitialLanguage` on `vendors.SonioxOmnioOptions`; `LanguageHints` lists the languages the caller is expected to use. Other Soniox session fields (for example `timezone`, `recognition_context`, `max_duration_ms` or `voice_isolation_enabled`) can be passed through `Params` on `vendors.SonioxOmnioOptions`; see the [Soniox Omnio configuration docs](https://docs.soniox.com/omnio/configuration).

### Transcripts

Caller transcripts arrive once per completed turn. Agent transcripts stream per sentence. The client uses `AgoraVoiceAI.init({ rtcEngine, rtmEngine, renderMode: TranscriptHelperMode.TEXT })` from `agora-agent-client-toolkit`, then listens for `TRANSCRIPT_UPDATED`, `AGENT_STATE_CHANGED`, `AGENT_METRICS`, `MESSAGE_ERROR` and `AGENT_ERROR`, and calls `ai.subscribeMessage(channel)`. Map speakers by the actual UIDs, not heuristics.

### Stop by session ID

`session.Stop` is tried first. If the in-memory session is gone, for example after a restart, stop by session ID with `client.Sessions.Stop` (`POST /v1/projects/{appid}/sessions/{id}:stop`). No feature header is needed after start. A session that is already gone or stopping counts as stopped:

```go
func (s v3SessionStopper) Stop(ctx context.Context, sessionID string) error {
	_, err := s.client.Sessions.Stop(ctx, sessionID)
	if sessionAlreadyStopped(err) {
		return nil
	}
	return err
}
```

`sessionAlreadyStopped` returns true for `404` `TaskNotFound` and for `409` with reason `TaskNotRunning` or `TaskConflict`.

### Client side

1. Fetch `/api/get_config`, then create the RTC client (`mode: "rtc"`) and join with the token, channel and `uid`.
2. Create `new AgoraRTM.RTM(appId, uid)`, `login({ token })`, and `subscribe(channel)` before starting the agent.
3. Publish the microphone track, then call `/api/startAgent`. Mute by sending silence first, then releasing the mic (see Gotchas).
4. Initialize `AgoraVoiceAI` with the RTC and RTM clients and subscribe to the channel.
5. Renew both tokens on `token-privilege-will-expire` with separate RTC and RTM token requests.
6. On hangup, unsubscribe from `AgoraVoiceAI`, leave the channel, and call `/api/stopAgent` with the `agentId`.

## API contract

The browser calls these through Next at `/api/*`. Go serves them without the `/api` prefix.

| Endpoint | Request | Response |
| -------- | ------- | -------- |
| `GET /api/get_config?channel=&uid=` | Both optional. A missing channel gets a generated name; a `uid` of 0 or less gets a random UID. | `{ code, msg, data: { app_id, token, uid, channel_name, agent_uid } }` |
| `POST /api/startAgent` | `{ channelName, rtcUid, userUid }` | `{ code, msg, data: { agent_id, channel_name, status } }` (`agent_id` is the v3 session ID) |
| `POST /api/stopAgent` | `{ agentId }` | `{ code, msg }` |

Validation errors return 400 with `{ "detail": "..." }` (empty `channelName`, `rtcUid` or `userUid` at 0 or less, empty `agentId`, a channel over 64 bytes, or a UID over 2147483647). If the server is missing configuration, every route returns 500.

## Customize

| Change | Where |
| ------ | ----- |
| Voice and model | `SONIOX_VOICE` and `SONIOX_MODEL` in `server/.env`. |
| Persona and greeting | `emmaPrompt` and `defaultGreeting` in `server/agent.go`. |
| Language | `SingleLanguage`, `InitialLanguage` and `LanguageHints` on `vendors.SonioxOmnioOptions`. |
| Idle timeout, max duration, audio scenario | `CreateSessionOptions` in `start` in `server/agent.go`. |
| Request or response fields | `server/main.go`, `client/src/services/api.ts` and `client/scripts/verify-api-contracts.ts`. Change all three together. |
| UI | `client/src/components/`, `client/src/lib/conversation.ts`, `client/src/types/conversation.ts`. |

Update `server/agent_test.go` and `server/main_test.go` when you change validation or the agent options. `server/agent_test.go` runs the real SDK against a local Platform API stub (`AGORA_AGENTS_V3_BASE_URL`) and asserts the exact v3 request.

## Verify

```bash
make fmt
make test
make build-backend
make verify-web      # doctor, API contract checks, Next build
cd server && go vet ./... && go test -count=1 ./...
```

These need no live credentials. For a live check, put real values in `server/.env`, run `make dev`, open the client, allow the microphone and speak. The agent greets you in the chosen voice, the transcript shows your turns once each and the agent's reply sentence by sentence, and ending the call stops the agent.

## Gotchas

- Keep the Soniox Omnio URL on the SDK default. The SDK detects Soniox Omnio as an Early Access provider and adds `agora-feature: avatar-actions` to the start request; do not add it by hand.
- Soniox Omnio runs as an ephemeral session only. The SDK rejects saving an Early Access provider as a reusable agent.
- Stop-by-ID uses `client.Sessions.Stop` with the session ID and needs no feature header. `404` and `409` `TaskNotRunning` / `TaskConflict` mean the session is already stopped.
- Do not send the v2-only fields `enable_rtm`, `data_channel`, `enable_metrics`, `enable_error_message`, `enable_string_uid` or `expires_in`. They do not exist in the v3 API; `MaxDuration` (`lifecycle.max_duration_ms`) replaces `expires_in`.
- Keep `AGORA_APP_CERTIFICATE` and `SONIOX_API_KEY` on the server. Never put them in `client/` or `NEXT_PUBLIC_*` variables.
- Tokens: the user UID must be non-zero for RTM. Tokens last one hour in this repo; renew RTC and RTM before expiry.
- The idle timeout is 30 seconds here (`IdleTimeout` in `CreateSessionOptions`, sent as `lifecycle.idle_timeout_ms`). It is how long the session may sit idle before the service ends it, so an abandoned call ends on its own. Raise it if quiet pauses should not end the call.
- There is no STT, LLM or TTS configuration. Do not add one next to the MLLM.
- Omnio decides the end of turn itself. Do not send `turn_detection` or `input_audio_transcription`.
- Do not add `client/app/api/**/route.ts`. Route handlers shadow the rewrites and `make verify` fails.
- `AGENT_BACKEND_URL` must be set for the client, or every `/api/*` call returns 404.
- CORS allows all origins in this demo. Restrict it before exposing the Go service publicly.
- Your Agora project must be entitled to the `avatar-actions` Early Access feature. A `400` or `403` on start usually means it is not.
- Soniox Omnio ends the user's turn when it hears silence, so a mute control must not stop or unpublish the mic track immediately. Send silence first (`track.setVolume(0)` for about 1.5 s), then call `track.setEnabled(false)` to release the device. Otherwise the user's turn never ends if they mute mid-sentence, because Omnio never hears the silence. Clear the pending release timer on unmute and on unmount. Do not unpublish to mute. See `client/src/components/ConversationComponent.tsx`:

```ts
const MUTE_RELEASE_DELAY_MS = 1500

// mute
track.setVolume(0) // still published, so silence is sent
muteReleaseTimer.current = setTimeout(() => {
  muteReleaseTimer.current = null
  track.setEnabled(false).catch((error) => {
    console.error('Failed to release microphone:', error)
  })
}, MUTE_RELEASE_DELAY_MS)

// unmute (also clear any pending release timer first)
await track.setEnabled(true)
track.setVolume(100)
```

## Related docs

- [L0 repo card](L0_repo_card.md)
- [Setup and commands](L1/01_setup.md)
- [Architecture](L1/02_architecture.md)
- [Code map](L1/03_code_map.md)
- [Conventions](L1/04_conventions.md)
- [Common workflows](L1/05_workflows.md)
- [Interfaces and events](L1/06_interfaces.md)
- [Gotchas](L1/07_gotchas.md)
- [Security](L1/08_security.md)
- [Managed agent config](L1/L2/managed_agent_config.md)
- [Session lifecycle](L1/L2/session_lifecycle.md)
- [Verification scripts](L1/L2/verification_scripts.md)
- [From-scratch bootstrap](L1/L2/from_scratch_bootstrap.md)
