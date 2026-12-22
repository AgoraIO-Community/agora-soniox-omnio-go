# 06 Interfaces

> Boundary contracts: Gin routes, Next rewrites, environment variables, and agent payload.

## Go Backend Routes

`server/main.go` registers these on a Gin router:

| Path           | Method | Request                                                         | Success (200)                                                                                | Errors                                                  |
| -------------- | ------ | --------------------------------------------------------------- | -------------------------------------------------------------------------------------------- | ------------------------------------------------------- |
| `/get_config`  | GET    | Query: optional `channel`, optional `uid`                       | `{ "code": 0, "msg": "success", "data": { app_id, token, uid, channel_name, agent_uid } }`   | `400` invalid uid, channel over 64 bytes or uid over 2147483647; `500` `service == nil`; `toHTTPError` |
| `/startAgent`  | POST   | JSON `{ channelName, rtcUid, userUid }` (`startAgentRequest`)   | `{ "code": 0, "msg": "success", "data": { agent_id, channel_name, status } }` (`agent_id` is the v3 session ID) | `400` invalid JSON or validation error (including channel over 64 bytes, UIDs over 2147483647); `500` other service errors |
| `/stopAgent`   | POST   | JSON `{ agentId }` (`stopAgentRequest`)                          | `{ "code": 0, "msg": "success" }`                                                            | `400` invalid JSON or validation error; `500` other service errors |

All routes go through `cors.New(...)` with `AllowAllOrigins: true` and methods `GET`/`POST`/`OPTIONS`.

`generateConfig` treats missing, zero, and negative UIDs as "generate a random user UID" and returns the generated value. This keeps the single RTC+RTM token usable for RTM, where `0` is not a valid login subject.

Error responses use `{ "detail": "..." }`, not the success envelope.

## Next.js Rewrites

`client/next.config.ts` registers these only when `AGENT_BACKEND_URL` is set:

| Source              | Destination                                  |
| ------------------- | -------------------------------------------- |
| `/api/get_config`   | `${AGENT_BACKEND_URL}/get_config`             |
| `/api/startAgent`   | `${AGENT_BACKEND_URL}/startAgent`             |
| `/api/stopAgent`    | `${AGENT_BACKEND_URL}/stopAgent`              |

`verify-api-contracts.ts` asserts that no `client/app/api/**/route.ts` files exist. Adding one would create a competing handler in front of the rewrite — don't.

## Environment Variables

| Scope                | Variable                                  |
| -------------------- | ----------------------------------------- |
| Go server (required) | `AGORA_APP_ID`, `AGORA_APP_CERTIFICATE`, `SONIOX_API_KEY` |
| Go server (optional) | `SONIOX_VOICE`, `SONIOX_MODEL`, `PORT`    |
| Next build           | `AGENT_BACKEND_URL`                       |
| Browser              | `NEXT_PUBLIC_AGENT_UID` (optional override) |

`AGENT_BACKEND_URL` is a Next **server**-time env var (used inside `next.config.ts`), not a `NEXT_PUBLIC_*` value — do not prefix it.

## Token Shape

`generateConfig` returns:

```json
{
  "app_id": "string",
  "token": "string",                // built by agentkit.GenerateClientToken
  "uid": "string",                  // serialized number
  "channel_name": "string",
  "agent_uid": "string"
}
```

Tokens expire after one hour. The same client token grants RTC and RTM privileges only; it cannot call the Conversational AI REST API.

## Agent Payload (Soniox Omnio MLLM)

The SDK sends `vendor: soniox` in a `pipeline.mode: realtime` pipeline with a single `mllm` block, and the Soniox key as `credential: {mode: byok, fields: {api_key}}`. Each start is an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`); Soniox Omnio is an Early Access provider, so the SDK adds `agora-feature: avatar-actions` to that request. No `turn_detection` is sent. The Go server does not POST a hand-written JSON payload to Agora — it uses the SDK builder chain in `server/agent.go`:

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

`start` then creates and starts the session:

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
```

```go
	// Start returns the session ID, which /stopAgent needs.
	agentID, err := session.Start(ctx)
```

On the wire this becomes `agent.instructions`, `agent.greeting`, `agent.pipeline.mllm`, `lifecycle: {idle_timeout_ms: 30000, max_duration_ms: 3600000}` and `transport: {type: rtc, channel, uid, subscribe_uids, token, audio_scenario: "chorus"}`. The v2-only fields (`enable_rtm`, `data_channel`, `enable_metrics`, `enable_error_message`, `enable_string_uid`, `expires_in`) are not sent.

## Stop by Session ID

`/stopAgent` stops through the in-memory session handle first. Without a handle (for example after a restart), `v3SessionStopper` calls `client.Sessions.Stop(ctx, sessionID)`, which sends `POST /v1/projects/{appid}/sessions/{id}:stop` with no feature header. `sessionAlreadyStopped` treats `404` `TaskNotFound` and `409` `TaskNotRunning` / `TaskConflict` as already stopped.

## RTM Event Shapes (Client-Side)

`AgoraVoiceAI` emits these toolkit events:

- `TRANSCRIPT_UPDATED` — `{ uid, text, status, timestamp }[]`
- `AGENT_STATE_CHANGED` — `AgentState`
- `AGENT_METRICS` — `{ type, name, value, timestamp }`
- `MESSAGE_ERROR` — `{ module, code, message, send_ts }`
- `MESSAGE_SAL_STATUS` — `{ status, timestamp }`
- `AGENT_ERROR` — SDK error info

`ConversationComponent.tsx` also attaches a raw RTM `message` listener as a fallback for the same `message.error` / `message.sal_status` JSON payloads.

## Internal Types

| Type                          | Lives in                                       | Notes                                            |
| ----------------------------- | ---------------------------------------------- | ------------------------------------------------ |
| `startAgentRequest`           | `server/main.go`                               | `channelName`, `rtcUid`, `userUid`               |
| `stopAgentRequest`            | `server/main.go`                               | `agentId`                                        |
| `configData`                  | `server/agent.go`                              | snake_case JSON tags                              |
| `startAgentResult`            | `server/agent.go`                              | `agent_id`, `channel_name`, `status`             |
| `AgoraTokenData`              | `client/src/types/conversation.ts`             | Used by `LandingPage` + `ConversationComponent`  |
| `AgoraRenewalTokens`          | `client/src/types/conversation.ts`             | Renewal handler payload                          |
| `ConversationComponentProps`  | `client/src/types/conversation.ts`             | Includes RTM client + data                        |

## Related Deep Dives

- [Managed Agent Config](L2/managed_agent_config.md) — Detailed field reference.
- [Verification Scripts](L2/verification_scripts.md) — How the contracts above are enforced in CI.
