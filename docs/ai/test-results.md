# Test results

Status: automated live smoke test and manual browser test passed on 2026-12-15 against the released SDK.

- Recipe: `agora-soniox-omnio-go`
- SDK: `agora-agents` 2.18.0 from the registry (Go module `github.com/AgoraIO/agora-agents-go/v2 v2.18.0` from proxy.golang.org, no `replace`)

## Automated checks

Run on 2026-12-15 after a clean module download:

| Command | Result |
| --- | --- |
| `go list -m github.com/AgoraIO/agora-agents-go/v2` | v2.18.0, no replace |
| `cd server && go build ./... && go vet ./... && go test ./...` | pass |
| `cd client && pnpm run lint` | pass |
| `make verify` (doctor, API contracts, build) | pass |
| `make verify-local-go` and `make verify-web-proxy` | pass |

## Agora CLI setup

Not run in this pass.

## Manual browser test

Manual browser test by the maintainer on 2026-12-15 with a real microphone: **pass**.

## Known limitation: latency metrics

Agora's Soniox integration does not publish latency metrics (RTM `message.metrics`) yet, so the latency panel stays empty. This is expected and not a demo bug.

## Live session

Automated end-to-end smoke test on 2026-12-15: **pass**.

- SDK tested: `agora-agents` 2.18.0 from the registry (`agora-agents-go/v2 v2.18.0`).
- Setup: the server was started locally and driven through its HTTP API. A headless RTC test client played a recorded question in place of a microphone. `SONIOX_MODEL` was unset, so the SDK default model applied.
- The agent started through the `/startAgent` endpoint (HTTP 200) and reached `RUNNING` on the preview endpoint.
- Audio: 38 audible greeting frames and 210 audible reply frames.
- History contained the greeting "Hi, I'm Emma. How can I help?", the caller's question, and an assistant reply.
- Routing: the outgoing connection went to `us-west-1-preview.ai.agora.io` (observed through a local CONNECT proxy; the live header and body cannot be observed without a code change). An offline capture of the same `start()` options against v2.18.0 showed `agora-feature: avatar-actions`, `vendor: soniox` and model `omnio-v1` (SDK default), and passed all 15 body checks.
- Stop through the `/stopAgent` endpoint returned HTTP 200, and the agent reached `STOPPED`.
- Not covered by the automated run: the browser UI, a real microphone, RTM transcripts in the browser, and mute during an utterance (the manual browser test covered the UI and microphone path).

## 2026-12-22: moved to SDK v3

The repo now uses `github.com/AgoraIO/agora-agents-go/v3` v3.0.0: each start is an ephemeral session (`POST /v1/projects/{appid}/sessions/ephemeral`, `agora-feature: avatar-actions` added by the SDK) and stop-by-ID uses `POST /v1/projects/{appid}/sessions/{id}:stop`. The results above were recorded against SDK v2, which the `v2` branch keeps. `server/agent_test.go` now asserts the v3 requests against a local Platform API stub.
