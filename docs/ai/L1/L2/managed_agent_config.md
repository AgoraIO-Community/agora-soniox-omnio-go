> **When to Read This:** Load this document when you are changing the agent's prompt, voice, model selection, session options, or the Soniox Omnio MLLM and preview routing on the Go side.

# Agent Config (Soniox Omnio MLLM)

## Where It Lives

All agent configuration is in `server/agent.go`. The browser sends `{ channelName, rtcUid, userUid }` to `POST /startAgent`, which calls `agentService.start(...)`. That function builds an SDK-driven agent and starts a session.

## The Agent Builder Chain

`agentkit.NewAgent` takes functional options. `AdvancedFeatures` and `Parameters` are options on the agent, not on the session. The agent is a single MLLM; there are no STT, LLM, or TTS settings. Omnio decides end of turn itself, so no turn detection is configured.

```go
agent := agentkit.NewAgent(
    s.sessionClient,
    agentkit.WithAdvancedFeatures(&agentkit.AdvancedFeatures{
        EnableRtm: &enableRTM, // true
    }),
    agentkit.WithParameters(&agentkit.SessionParams{
        DataChannel:        &dataChannel,        // "rtm"
        EnableErrorMessage: &enableErrorMessage, // true
        EnableMetrics:      &enableMetrics,      // true
    }),
).WithMllm(vendors.NewSonioxOmnio(vendors.SonioxOmnioOptions{
    APIKey:          s.sonioxAPIKey, // SONIOX_API_KEY
    Voice:           s.sonioxVoice,  // SONIOX_VOICE, default "Emma"
    Model:           s.sonioxModel,  // SONIOX_MODEL; empty uses the SDK default "omnio-v1"
    Instructions:    emmaPrompt,
    GreetingMessage: s.greeting,
}))
```

`SonioxOmnio` sends `vendor: soniox` and defaults the URL (`wss://interactions-rt.soniox.com/v1/interactions-websocket`). `Instructions` becomes the system message. The SDK sends no `turn_detection` and no `input_audio_transcription`. The model defaults to `omnio-v1`. The SDK routes every `vendor: soniox` MLLM through Agora's preview endpoint with `agora-feature: avatar-actions`; the model and URL play no part in routing. This support ships in `agora-agents-go/v2` v2.18.0, which `server/go.mod` requires.

## Session Options

`CreateSession` takes the `AgoraClient` as its first argument, then the session options struct. `session.Start(ctx)` is called separately and returns the `agentID`.

```go
session := agent.CreateSession(s.sessionClient, agentkit.CreateSessionOptions{
    Channel:         channelName,
    AgentUID:        strconv.Itoa(agentUID),
    RemoteUIDs:      []string{strconv.Itoa(userUID)},
    EnableStringUID: &enableStringUID,  // false
    IdleTimeout:     &idleTimeout,      // 30
    ExpiresIn:       expiresIn,
})

agentID, err := session.Start(ctx)
```

| Option            | Effect                                                                      |
| ----------------- | --------------------------------------------------------------------------- |
| `Channel`         | The RTC channel the agent joins.                                            |
| `AgentUID`        | UID the agent occupies; the backend returns this as `agent_uid` for the web client. |
| `RemoteUIDs`      | Restricts the agent to the requester's UID; prevents cross-channel sniping. |
| `EnableStringUID` | `false` keeps UIDs numeric for both RTC and RTM.                            |
| `IdleTimeout`     | Seconds of silence before the session ends.                                 |
| `ExpiresIn`       | Hard ceiling on session length, mirrors the 1-hour token.                   |

`DataChannel`, `EnableRtm`, and `EnableErrorMessage` are **not** session options — they live on the agent via `agentkit.WithAdvancedFeatures` and `agentkit.WithParameters`.

## Editing Each Surface

### Change the prompt

Edit the `emmaPrompt` string constant at the top of `agent.go`; it is sent as the MLLM system message. Keep it concise.

### Change the greeting

Change `defaultGreeting` in `server/agent.go`.

### Change the voice or model

Set `SONIOX_VOICE` and `SONIOX_MODEL` in `server/.env`. Leave `SONIOX_MODEL` unset to use the SDK default `omnio-v1`. Other Soniox session fields (for example `timezone`, `recognition_context`, `max_duration_ms` or `voice_isolation_enabled`) can be passed through `Params` on `SonioxOmnioOptions`; see the [Soniox Omnio configuration docs](https://docs.soniox.com/omnio/configuration). To pin the language, set `SingleLanguage` and `InitialLanguage` on `SonioxOmnioOptions`.

### Session-Level Tuning

- Lower `IdleTimeout` (e.g. 15) for short demos. It is a pointer field (`&idleTimeout`).
- `DataChannel`, `EnableErrorMessage`, and `EnableMetrics` are set via `agentkit.WithParameters(&agentkit.SessionParams{...})` on the agent, not in `CreateSessionOptions`.
- Switch `DataChannel` to `"sct"` only if you are not relying on RTM transcripts or the current RTM event handlers.

## Response Contract

`startAgent` returns:

```json
{
  "code": 0,
  "msg": "success",
  "data": {
    "agent_id": "string",
    "channel_name": "string",
    "status": "started"
  }
}
```

The client stores `agent_id` in `agoraData` and later passes it to `/api/stopAgent`.

Stop is best-effort from the browser perspective: `LandingPage` catches and logs stop failures. On the server, `agentService.stop` tries `session.Stop(ctx)` on the in-memory session first (mutex-protected), then falls back to `previewStopper`, which calls `Agents.Stop` with `PreviewRequestOptions(PreviewFeatureSonioxOmnio)` and a ConvoAI token (`AgoraClient.StopAgent` is production-only and cannot stop preview agents). A 404 is treated as already stopped.

## Verification

`server/main_test.go` exercises:

- `newAgentService` env requirement (error when `AGORA_APP_ID`, `AGORA_APP_CERTIFICATE`, or `SONIOX_API_KEY` is missing).
- `generateConfig` UID generation behavior.
- `start` / `stop` validation behavior.

`server/agent_test.go` uses a recording HTTP client to assert the Soniox Omnio `mllm` body (no `enable`, `turn_detection` or `input_audio_transcription`), the preview base URL, the `agora-feature: avatar-actions` header on start and stop, and the 404-as-stopped stop behavior.

After editing `agent.go`, run `make fmt && make verify-backend`.

## Failure Modes

| Symptom                                              | Cause                                                                  |
| ---------------------------------------------------- | ---------------------------------------------------------------------- |
| `500 Service not properly configured`                | Missing Agora or Soniox env vars in `server/.env`.       |
| Agent joins but never speaks                         | Wrong `SONIOX_API_KEY`.                    |
| Agent state stuck in `IDLE`                          | `EnableRtm` is `false` in `WithAdvancedFeatures`, or RTM subscribed before login. |
| Metrics events missing                               | `EnableMetrics` is not true, `DataChannel` is not `"rtm"`, or the service did not emit metrics. |
| Build fails: `unknown field`                         | SDK version mismatch; run `go mod tidy` and check `server/go.mod`.      |

## See Also

- [Back to Architecture](../02_architecture.md)
- [Back to Workflows](../05_workflows.md)
- [Session Lifecycle](session_lifecycle.md)
