# Design

## Context

See `proposal.md` for why; the research behind every number here is `docs/spikes/pet-view.md` (latency measurements, option comparisons) and the reference look is `docs/spikes/pet-view/prototype.html`.

Today (`main`): `clawsh hook <Event>` posts `api.HookEvent` to `POST /v1/hooks`; `Session.ApplyHook` maps `UserPromptSubmit` → `working`, `Stop`/`SessionStart` → `idle`, `Notification` → `needs_input` and ignores every other event. `clawsh web` pushes a polled overview over SSE (`internal/web/events.go`) and only polls while a tab listens. Themes (#52) expose colours as CSS variables in `app.css`, including `--host-colors`, read by `hostColor()` in `app.js`. Hooks are installed by hand until #35.

Constraints from `CLAUDE.md`: stdlib only, `CGO_ENABLED=0` on three OSes, types in `internal/api` first with an e2e test, single writer per connection, a slow viewer is dropped and never blocks a session.

## Goals / Non-Goals

**Goals:**
- A pet state per session and sub-agent that is cheap to compute on every hook and cheap to stream.
- Keep `Session.Status` and the overview stream exactly as they are.
- Old agents, old hooks and old browsers keep working: every addition is optional.

**Non-Goals:**
- Installing hooks (#35), sound, persistence, custom pets.
- Pets for external (`clawsh mcp`) sessions beyond alive/gone: their hooks carry no `CLAWSH_SESSION_ID`, and #33 ignores them.
- Showing reasoning text: no hook exposes it; `thinking` shows a fixed "Hmm…".

## Decisions

### 1. State table

Pet state is a function of the latest relevant event per `(session, agent_id)`.

| Pet state | Trigger | Ends |
| --- | --- | --- |
| sleeping | `SessionStart`; no hook for 10 min | next hook |
| idle | 4 s after `Stop`; `Notification` type `idle_prompt` cleared; no hook yet | next hook |
| thinking | `UserPromptSubmit`; `PostToolUse`; `tool` older than 60 s | first text or tool |
| talking | `MessageDisplay` | `Stop`, next tool |
| tool (read/edit/run/web) | `PreToolUse` (`Read`/`Grep`/`Glob`, `Edit`/`Write`/`NotebookEdit`, `Bash`, `WebFetch`/`WebSearch`; others map to `run`) | `Post*`, next `PreToolUse` |
| waiting | `Notification` | next state-changing hook |
| happy | `Stop` | 4 s → idle |
| hurt | `StopFailure`, `PostToolUseFailure` | 3 s → previous state |
| leaving | `SessionEnd`, process exit | removed |

Sub-agents use idle / working / hurt / leaving only. The tool kind is decided in the browser from `tool`; the agent sends the raw `tool_name` so new tools need no agent change.

The `Session.Status` mapping from #33 stays as is; pet state is a separate, finer view.

### 2. Separate activity stream, not the overview
**Chosen:** agent `GET /v1/activity` (SSE, snapshot first) and web `GET /api/activity`.
**Rejected:** adding pet fields to `api.Session`. The overview is diffed and re-sent to every tab on any change, so each `MessageDisplay` delta would resend the whole overview.
A separate SSE stream follows the existing `events.go` pattern; snapshot-first means reconnects need no replay buffer, so the stream can be lossy.

### 3. Wire types (draft, `internal/api`)

```go
type Activity struct {
	Session   string    `json:"session"`
	Agent     string    `json:"agent,omitempty"`      // Claude agent_id; empty = the session
	AgentType string    `json:"agent_type,omitempty"`
	Kind      string    `json:"kind"` // prompt|text|tool|tool_done|tool_failed|waiting|done|failed|sub_start|sub_stop|end
	Tool      string    `json:"tool,omitempty"`
	Text      string    `json:"text,omitempty"` // ≤80 chars, args reduced; empty with --no-bubbles
	At        time.Time `json:"at"`
}
type ActivitySnapshot struct{ Pets []PetState `json:"pets"` }
type PetState struct {
	Session string   `json:"session"`
	State   string   `json:"state"`
	Tool    string   `json:"tool,omitempty"`
	Subs    []string `json:"subs,omitempty"`
	SubsMore int     `json:"subs_more,omitempty"`
	Bubble  string   `json:"bubble,omitempty"`
}
```
SSE event names: `snapshot`, `activity`. The web proxy adds `host` to each. `HookEvent` gains `AgentID`, `AgentType`, `ToolName`, `ToolArg`, `LastAssistantMessage`, `Delta`, `NotificationType`, all `omitempty`. Claude Code's `tool_input` is **not** forwarded: `clawsh hook` reduces it to `ToolArg` (file basename, command first word) before posting, so a raw command never reaches the agent either. The agent still caps every text at 80 chars.

### 4. Where state lives
A `pets` struct per `Session` under the session mutex, updated in `ApplyHook`; timers for happy→idle, hurt→previous and decay are evaluated lazily (on read and on a 1 s ticker of the activity hub), not with a goroutine per pet. A per-agent `activityHub` fans out to subscriber channels with non-blocking sends, like attach.

### 5. Bubbles on by default, `--no-bubbles` to turn off
The audience is unchanged (anyone with the web UI can already attach and read the terminal); the new copy is memory-only and reduced. The switch sits on the agent, so the machine that owns the text decides. Alternative (opt-in `clawsh web --pets`) rejected: pets without bubbles are the dull case.

### 6. Rendering: DOM + SVG, generated in `pets.js`
Chosen over `<canvas>`: crisp at any DPR, themed by CSS variables, native focus/click/`title`, and 250 elements animated only through `transform`/`opacity` stay on the compositor. SVG is rebuilt only on state change. Generation is the prototype's `gen()`: FNV-1a of the id seeds mulberry32; draw order body, eyes, ears, pattern, accessory, name. **The draw order is frozen once shipped.** Colour: `hash(host) % hostColors().length`, the same as `hostColor()`.
Layout: random walk (new target every 4 s, 3 s transition), sub-pets orbit (2.5 s); > 60 pets → grid.

### 7. Hook latency
`MessageDisplay` blocks display of each batch. Measured: native `clawsh hook` p50 3.0 ms vs 1.1 ms spawn floor; via the npm launcher add ~22 ms of Node start. Acceptable; #35 should call the native binary. If a host proves too slow, leaving `MessageDisplay` uninstalled degrades to bubbles from `Stop` and tools only; no code path depends on it.

## Risks / Trade-offs

- [Hooks not installed → dull pets] → hint in the view; value depends on #35.
- [`MessageDisplay`, `SubagentStart/Stop`, `agent_id` depend on the Claude Code version] → every field optional; missing events only remove bubbles or sub-pets.
- [Windows spawn latency for `MessageDisplay` unmeasured] → manual check before recommending it in #35's install.
- [Text crosses two more hops] → 80-char cap, argument reduction in `clawsh hook`, no persistence, `--no-bubbles`.
- [Draw order change re-skins every pet] → determinism test pins a few ids to their SVG.
- [Art may not be "fun enough"] → human review of the prototype (PR #73 manual check) before task group 4 starts.

## Migration Plan

Additive. Old agent + new web: `/v1/activity` 404 → host omitted from pets, cards unaffected. New agent + old hooks: fewer states. Rollback is reverting the PRs; nothing is stored.

## Open Questions

- Pet art may be redrawn by hand after the human review; that changes `pets.js` only, not the specs.
