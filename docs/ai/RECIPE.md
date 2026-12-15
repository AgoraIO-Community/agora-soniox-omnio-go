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
  - id: agent.soniox-preview-route
    summary: the SDK routes every vendor soniox MLLM through the preview endpoint, and stop-by-ID uses PreviewRequestOptions(PreviewFeatureSonioxOmnio)
  - id: audio.mute-sends-silence
    summary: muting sends silence before releasing the mic so Omnio hears the silence that ends the user's turn
stable_contracts:
  - id: env.required
    summary: AGORA_APP_ID, AGORA_APP_CERTIFICATE and SONIOX_API_KEY are required by the Go server; SONIOX_VOICE (default Emma), SONIOX_MODEL (SDK default omnio-v1) and PORT are optional
  - id: api.config
    summary: GET /api/get_config returns app_id, token, uid, channel_name, and agent_uid
  - id: api.lifecycle
    summary: POST /api/startAgent starts a session; POST /api/stopAgent stops it by agentId
  - id: verification.make
    summary: root Make targets are the canonical setup, dev, build, test, and verification interface
---

# Build a Soniox Omnio voice agent with Agora (Go)

## Goal

Add a voice agent powered by Soniox Omnio to a Go application. Omnio is a speech-to-speech model: it hears the caller and speaks the reply, with no separate STT, LLM or TTS stage. A Go backend issues Agora tokens and starts the agent in an Agora channel through the Agora Go Agent SDK. A browser client joins the same channel over RTC, publishes the microphone, and receives transcripts, agent state and metrics over RTM.

This repo is a complete working example: a Gin backend plus a Next.js client. Soniox Omnio is served through Agora's preview endpoint.

## Stack and prerequisites

- Go 1.23 or newer (`server/go.mod` declares `go 1.23.0`).
- Node.js 22 or newer and pnpm for the example client (`packageManager` is `pnpm@10.23.0`). GNU Make.
- Go SDK: `github.com/AgoraIO/agora-agents-go/v2` v2.18.0 or later (`SonioxOmnio` ships in v2.18.0). Install it in your own app:

  ```bash
  go get github.com/AgoraIO/agora-agents-go/v2@v2.18.0
  ```

- An Agora project with an App ID, an App Certificate and Conversational AI enabled ([Agora Console](https://console.agora.io/)).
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
- [`server/agent.go`](../../server/agent.go): token generation, validation, the Soniox Omnio agent, session start and stop, and the preview stop fallback.
- [`client/next.config.ts`](../../client/next.config.ts): rewrites `/api/*` to `AGENT_BACKEND_URL`.
- [`client/src/services/api.ts`](../../client/src/services/api.ts): browser calls to `/api/*`.
- [`client/src/components/LandingPage.tsx`](../../client/src/components/LandingPage.tsx): bootstrap, RTM login and token renewal.
- [`client/src/components/ConversationComponent.tsx`](../../client/src/components/ConversationComponent.tsx): RTC join, `AgoraVoiceAI`, transcript, metrics and microphone.

Flow:

1. The browser calls `GET /api/get_config`. Go returns `app_id`, a token, the user `uid`, a channel name and an `agent_uid`.
2. The browser joins RTC, logs in to RTM with the same token and user UID, subscribes to the channel, and publishes the microphone.
3. The browser calls `POST /api/startAgent`. Go builds the Soniox Omnio agent and starts a session.
4. The agent joins the channel. Transcripts, agent state, metrics and errors reach the browser over RTM.
5. On hangup the browser calls `POST /api/stopAgent` with the `agentId`.

## How the agent is configured

### Generate RTC + RTM tokens

One token from `GenerateConvoAIToken` carries both RTC and RTM privileges. The UID must be concrete and non-zero, because RTM login is bound to it ([`server/agent.go`](../../server/agent.go)):

```go
expiry, err := agentkit.ExpiresInHours(1)
token, err := agentkit.GenerateConvoAIToken(agentkit.GenerateConvoAITokenOptions{
	AppID:          s.appID,
	AppCertificate: s.certificate,
	ChannelName:    channelName,
	UID:            userUID,
	TokenExpire:    expiry,
})
```

Create the SDK client once at startup:

```go
agoraClient := agentkit.NewAgoraClient(agentkit.AgoraClientOptions{
	Area:           option.AreaUS,
	AppID:          appID,
	AppCertificate: certificate,
})
```

### Build and start the agent

```go
agent := agentkit.NewAgent(
	s.sessionClient,
	// RTM delivers transcripts, agent state, metrics and errors to the browser.
	agentkit.WithAdvancedFeatures(&agentkit.AdvancedFeatures{
		EnableRtm: &enableRTM,
	}),
	agentkit.WithParameters(&agentkit.SessionParams{
		DataChannel:        &dataChannel, // "rtm"
		EnableErrorMessage: &enableErrorMessage,
		EnableMetrics:      &enableMetrics,
	}),
).WithMllm(vendors.NewSonioxOmnio(vendors.SonioxOmnioOptions{
	APIKey:          s.sonioxAPIKey,
	Voice:           s.sonioxVoice, // default "Emma"
	Model:           s.sonioxModel, // empty uses the SDK default "omnio-v1"
	Instructions:    emmaPrompt,
	GreetingMessage: s.greeting,
}))

session := agent.CreateSession(agentkit.CreateSessionOptions{
	Channel:         channelName,
	AgentUID:        strconv.Itoa(agentUID),
	RemoteUIDs:      []string{strconv.Itoa(userUID)},
	EnableStringUID: &enableStringUID, // false
	IdleTimeout:     &idleTimeout,     // 30 seconds
	ExpiresIn:       expiresIn,
})
agentID, err := session.Start(ctx)
```

`enableRTM`, `enableErrorMessage` and `enableMetrics` are `true`, and `dataChannel` is `agentkit.ParametersDataChannel("rtm")`. Keep the returned `agentID`; the client needs it to stop the session. This repo also keeps the `session` in memory, keyed by agent ID.

### What the SDK does for you

- It sends `vendor: soniox` with the Soniox Omnio URL `wss://interactions-rt.soniox.com/v1/interactions-websocket`. You do not set it.
- `Model` defaults to `omnio-v1` and `Voice` to `Emma`. The demo passes `SONIOX_MODEL` only when it is set.
- It sets `advanced_features.enable_mllm`.
- It routes every `vendor: soniox` MLLM, for the whole session lifecycle, through Agora's preview endpoint with `agora-feature: avatar-actions`. The model and URL play no part. No headers or extra code are needed for start.
- `Voice` is sent as `mllm.params.voice`. `Instructions` becomes the system message and `GreetingMessage` is spoken when the agent joins.

### Turn detection and language

Soniox Omnio decides the end of each turn itself. The SDK sends no `turn_detection`, and there is no option for it. By default Omnio answers in the language the caller speaks. To pin the call to one language, set `SingleLanguage` and `InitialLanguage` on `vendors.SonioxOmnioOptions`; `LanguageHints` lists the languages the caller is expected to use. Other Soniox session fields (for example `timezone`, `recognition_context`, `max_duration_ms` or `voice_isolation_enabled`) can be passed through `Params` on `vendors.SonioxOmnioOptions`; see the [Soniox Omnio configuration docs](https://docs.soniox.com/omnio/configuration).

### Transcripts

Caller transcripts arrive once per completed turn. Agent transcripts stream per sentence. The client uses `AgoraVoiceAI.init({ rtcEngine, rtmEngine, renderMode: TranscriptHelperMode.TEXT })` from `agora-agent-client-toolkit`, then listens for `TRANSCRIPT_UPDATED`, `AGENT_STATE_CHANGED`, `AGENT_METRICS`, `MESSAGE_ERROR` and `AGENT_ERROR`, and calls `ai.subscribeMessage(channel)`. Map speakers by the actual UIDs, not heuristics.

### Stop by agent ID

`session.Stop` is tried first. If the in-memory session is gone, for example after a restart, stop by ID. `client.StopAgent` targets production only and does not know preview agents, so call `Agents.Stop` with a ConvoAI token and the preview request options:

```go
token, err := agentkit.GenerateConvoAIToken(agentkit.GenerateConvoAITokenOptions{
	AppID:          p.client.AppID(),
	AppCertificate: p.client.AppCertificate(),
	ChannelName:    "stop",
	UID:            0,
})
opts := append([]option.RequestOption{option.WithToken(token)},
	p.client.PreviewRequestOptions(agentkit.PreviewFeatureSonioxOmnio)...)
err = p.client.Agents.Stop(ctx, &Agora.StopAgentsRequest{Appid: p.client.AppID(), AgentID: agentID}, opts...)
var apiErr *core.APIError
if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
	return nil // already stopped
}
```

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
| `POST /api/startAgent` | `{ channelName, rtcUid, userUid }` | `{ code, msg, data: { agent_id, channel_name, status } }` |
| `POST /api/stopAgent` | `{ agentId }` | `{ code, msg }` |

Validation errors return 400 with `{ "detail": "..." }` (empty `channelName`, `rtcUid` or `userUid` at 0 or less, empty `agentId`). If the server is missing configuration, every route returns 500.

## Customize

| Change | Where |
| ------ | ----- |
| Voice and model | `SONIOX_VOICE` and `SONIOX_MODEL` in `server/.env`. |
| Persona and greeting | `emmaPrompt` and `defaultGreeting` in `server/agent.go`. |
| Language | `SingleLanguage`, `InitialLanguage` and `LanguageHints` on `vendors.SonioxOmnioOptions`. |
| RTM, metrics, idle timeout, expiry | `WithParameters`, `WithAdvancedFeatures` and `CreateSessionOptions` in `server/agent.go`. |
| Request or response fields | `server/main.go`, `client/src/services/api.ts` and `client/scripts/verify-api-contracts.ts`. Change all three together. |
| UI | `client/src/components/`, `client/src/lib/conversation.ts`, `client/src/types/conversation.ts`. |

Update `server/agent_test.go` and `server/main_test.go` when you change validation or the agent options.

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

- Keep the Soniox Omnio URL on the SDK default. Routing does not depend on the model or URL: the SDK routes every `vendor: soniox` MLLM through Agora's preview endpoint with `agora-feature: avatar-actions`.
- Stop-by-ID must use `PreviewRequestOptions(agentkit.PreviewFeatureSonioxOmnio)` plus a ConvoAI token. `AgoraClient.StopAgent` is production-only and cannot find a preview agent.
- Keep `AGORA_APP_CERTIFICATE` and `SONIOX_API_KEY` on the server. Never put them in `client/` or `NEXT_PUBLIC_*` variables.
- Tokens: the user UID must be non-zero for RTM. Tokens last one hour in this repo; renew RTC and RTM before expiry.
- `idle_timeout` is 30 seconds here (`IdleTimeout` in `CreateSessionOptions`). It is how long the session may sit idle before the service ends it, so an abandoned call ends on its own. Raise it if quiet pauses should not end the call.
- There is no STT, LLM or TTS configuration. Do not add one next to the MLLM.
- Omnio decides the end of turn itself. Do not send `turn_detection` or `input_audio_transcription`.
- Do not add `client/app/api/**/route.ts`. Route handlers shadow the rewrites and `make verify` fails.
- `AGENT_BACKEND_URL` must be set for the client, or every `/api/*` call returns 404.
- CORS allows all origins in this demo. Restrict it before exposing the Go service publicly.
- The Conversational AI preview endpoint must be reachable from your Agora project. A `503` on join usually means the session did not reach the preview endpoint.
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
