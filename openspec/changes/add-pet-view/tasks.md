# Tasks

Each group is one PR (follow-ups A–D of `docs/spikes/pet-view.md`); groups 1–3 are `release:minor`.

## 1. Hooks carry pet data (agent + api)

- [ ] 1.1 Add `ToolArg`, `AgentID`, `AgentType`, `ToolName`, `LastAssistantMessage`, `Delta`, `NotificationType` (all `omitempty`) to `api.HookEvent`, plus `Activity`, `ActivitySnapshot`, `PetState`; document `GET /v1/activity` in the protocol comment of `internal/api/types.go`; verify `make vet` passes
- [ ] 1.2 `clawsh hook` fills the new fields from stdin and reduces `tool_input` to `ToolArg` (basename for file tools, first word for `Bash`, host for web tools); verify with a unit test that a `Bash` input with a bearer token posts only `curl`
- [ ] 1.3 Per-session pet state in `internal/agent` driven by `ApplyHook` (table in `design.md` §1, decay 60 s / 10 min, happy 4 s, hurt 3 s, sub-agents capped at 6 with `subs_more`), leaving `Session.Status` unchanged; verify with table-driven unit tests per row, including the existing status tests still passing
- [ ] 1.4 Activity hub with non-blocking fan-out, 250 ms text coalescing and 80-char cap; `GET /v1/activity` SSE (snapshot then events, bearer auth); verify with e2e tests in `e2e_test.go`: late subscriber sees `thinking`, sub-agent add/remove, 401 without token, slow subscriber dropped while `POST /v1/hooks` stays fast, unknown session yields nothing
- [ ] 1.5 `clawsh agent --no-bubbles`; verify with an e2e test that `done` and snapshot carry no text
- [ ] 1.6 Update `docs/wiki` (agent flags, protocol, hook events used) and verify `node scripts/docs/build.mjs` passes; `make vet` and `make test` green

## 2. Web proxy for activity

- [ ] 2.1 Hub client for `/v1/activity` (SSE reader, 404 = unsupported) in `internal/hub`; verify with a test against an `httptest` agent
- [ ] 2.2 `GET /api/activity` in `internal/web` following the `events.go` pattern: one writer per tab, access-key auth, host-tagged events, merged snapshot, upstream streams only while a tab listens, retry of unreachable hosts; verify with tests using two fake agents (one old, 404) for each scenario in `specs/web-activity/spec.md`
- [ ] 2.3 Update `docs/wiki/Web-UI.md` (endpoint) and verify the docs build passes; `make test` green

## 3. Pet view UI

- [ ] 3.1 Move the prototype's `gen()` to `internal/web/static/pets.js` with the frozen draw order and host colour from `hostColors()`; verify with a determinism test in `npm/test/` pinning the SVG of three ids
- [ ] 3.2 `#/pets` route and "cards | pets" dashboard toggle in `app.js` (stored in `localStorage`); verify in Playwright that the toggle survives reload
- [ ] 3.3 Stage rendering from `/api/activity`: states and labels, bubbles via `textContent` with 900 ms rate limit, sub-pets with `+N`, enter/leave animations, click/Enter to `#/s/<host>/<id>`, no-hooks hint; verify in Playwright against `clawsh web` with an agent running `/bin/sh` and posted hooks, including the HTML-in-text scenario
- [ ] 3.4 Accessible list fallback, focusable pets, reduced motion, grid above 60 pets, colours only from theme tokens in `app.css`; verify in Playwright with `reducedMotion: 'reduce'`, 61 fake sessions, and a light and a dark theme with no console errors
- [ ] 3.5 Add `pets.js` to `TestStaticAssetsServed`; update `docs/wiki/Web-UI.md` with the pet view; verify `make test` and the docs build pass

## 4. Integration

- [ ] 4.1 End-to-end manual check: two hosts, real `claude` with hooks installed by hand, sub-agents, `--no-bubbles` on one host; confirm every spec scenario visible in the browser
- [ ] 4.2 Windows: time `clawsh hook MessageDisplay` (p50/p95 over 300 runs) and record it in `docs/spikes/pet-view.md`

## Workflow follow-up

- Human review of the prototype's art (PR #73 manual check) before group 3 starts.
- #35 (hook install) should register the new events and call the native binary, not the npm launcher.
- Archive the change once groups 1–4 are merged.
