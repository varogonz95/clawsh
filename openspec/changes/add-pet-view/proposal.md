# Proposal

## Why

The web UI shows sessions as cards with a coarse status (`running`, `working`, `idle`, `needs_input`, `exited`). Issue #72 asks for a playful view where every session is a generated pet that reacts to what Claude is doing, talks in bubbles and spawns sub-pets for sub-agents. The spike in `docs/spikes/pet-view.md` (PR #73) showed it is feasible with hooks that already exist (#33 merged) and a prototype; this change turns the spike into an agreed contract.

## What Changes

- The agent turns hook events into a per-session **activity** stream and a current **pet state** per session and sub-agent, served as `GET /v1/activity` (SSE, first message a snapshot). Text is capped at 80 characters on the agent. Nothing is persisted.
- `api.HookEvent` gains optional fields (`agent_id`, `agent_type`, `tool_name`, `tool_arg`, `last_assistant_message`, `delta`, `notification_type`); `clawsh hook` forwards them, reducing the tool input to `tool_arg` (basename or first word) so raw commands never leave the hook. Additive: old hooks and old agents keep working.
- The agent recognises more hook events than #33 does: `PreToolUse`, `PostToolUse`, `PostToolUseFailure`, `StopFailure`, `SubagentStart`, `SubagentStop`, `SessionEnd`, `MessageDisplay`. The coarse `Session.Status` mapping is unchanged.
- New agent flag `clawsh agent --no-bubbles`: activity carries states and tool names but no assistant text.
- `clawsh web` merges the per-host streams into one `GET /api/activity` SSE for the browser.
- Web UI: a `#/pets` route and a "cards | pets" toggle on the dashboard (remembered per browser). Each session is a deterministic pet generated from its id and coloured by its host; sub-agents are small sub-pets; click a pet to attach. Reduced-motion and an accessible list fallback are included.
- Docs: `docs/wiki/Web-UI.md`, the protocol comment in `internal/api/types.go`, and the agent flags page.

Not in this change: installing the hooks (#35), sound, persisting pet state, custom pets.

## Capabilities

### New Capabilities
- `session-activity`: the agent's per-session activity events and pet state derived from Claude Code hooks, the `/v1/activity` stream, and the privacy rules for text that leaves the machine.
- `web-activity`: `clawsh web`'s merged activity stream for browser tabs.
- `pet-view`: the web UI's pet view: placement, deterministic generation, states, bubbles, sub-pets, motion and accessibility.

### Modified Capabilities
<!-- None: openspec/specs/ is empty; existing hook ingest (#33) has no spec yet. -->

## Impact

- `internal/api/types.go`: new `Activity`, `ActivitySnapshot`, `PetState` types; optional fields on `HookEvent`; protocol comment.
- `cmd/clawsh` (`hook` forwards new fields; `agent --no-bubbles`).
- `internal/agent`: activity derivation, SSE handler, e2e tests in `e2e_test.go`.
- `internal/hub`: client for the agent stream.
- `internal/web`: `/api/activity` proxy (`events.go` pattern); static `pets.js`, `app.css`, `app.js` route and toggle; `TestStaticAssetsServed`.
- `npm/test/`: a determinism test for pet generation.
- No new dependencies. Product change, `release:minor`.
- Depends on #35 for a good out-of-the-box experience (without hooks, pets are only alive or leaving).
