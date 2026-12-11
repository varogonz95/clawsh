# Protocol

The agent speaks JSON over HTTP plus one WebSocket endpoint. The Go types live in `internal/api/types.go`. The protocol isn't versioned separately; `GET /v1/health` reports the agent's build version.

## Auth

Every endpoint except `/v1/health` requires:

```
Authorization: Bearer <token>
```

Failures return `401` with `{"error":"unauthorized"}`. All errors use `{"error":"<message>"}`.

## Endpoints

| Method | Path | |
|---|---|---|
| `GET` | `/v1/health` | `{"host","os","version"}`; no auth |
| `GET` | `/v1/sessions?filter=` | Array of sessions. `filter` is `live` (default: the sessions the agent holds, oldest first), `past` ([past sessions](#past-sessions), newest first) or `all` (live, then past); anything else is `400` |
| `POST` | `/v1/sessions` | Create a session. Body: `name`, `dir`, `args`, `cols`, `rows`, `workspace` (bool: write a `.clawsh` marker file in `dir` unless one exists; a write failure is logged and does not fail the session), `resume` (continue a [past session](#past-sessions)) |
| `DELETE` | `/v1/sessions/{id}` | Stop and remove a session |
| `GET` | `/v1/sessions/{id}/attach` | WebSocket upgrade |
| `GET` | `/v1/dirs/recent` | `{"dirs":[...]}`: folders sessions were started in, most recent first (at most 20), without folders that no longer exist; `[]` when the agent keeps no history |
| `GET` | `/v1/dirs/list?path=<p>` | `{"path":...,"parent":...,"dirs":[...]}`: the immediate subfolders of one folder, for a folder picker. `path` empty or `~` is the agent user's home, `~/x` is expanded. `path` is the absolute folder, `parent` its parent (`""` at a filesystem root), `dirs` the subfolder names (not paths; dot-folders and symlinks to folders included, files never), sorted case-insensitively, at most 1000, never null. 400 if the path does not exist or is not a folder, 403 if it is unreadable |
| `GET` | `/v1/external` | Array of external sessions, oldest first |
| `PUT` | `/v1/external/{id}` | Announce or renew an external session |
| `DELETE` | `/v1/external/{id}` | Withdraw an external session |
| `POST` | `/v1/hooks` | Report a Claude Code hook event (`204` applied, `202` ignored, `400` bad JSON) |

`{id}` may be a unique prefix. An ambiguous prefix or unknown ID is an error.

### Session

```json
{
  "id": "815856a6",
  "name": "api",
  "dir": "/home/alvaro/src/api",
  "args": ["--resume"],
  "pid": 41233,
  "created": "2026-09-30T10:12:00Z",
  "status": "running",
  "viewers": 1
}
```

`status` is `running` (live, no hook seen yet), `working`, `idle`, `needs_input` (driven by [hooks](#hooks)), or `exited`; `gone` is reserved for external sessions. An exited session stays `exited`. `origin` is `managed` for sessions the agent spawned. `exit_code` is present only once exited; `args` only when non-empty. `claude_session_id`, `transcript` and `last_event` appear after the first hook.

### Create request

```json
{ "name": "api", "dir": "~/src/api", "args": ["--resume"], "cols": 120, "rows": 40 }
```

All fields are optional. `dir` defaults to the agent user's home and `~` is expanded on the agent. Size defaults to 120×40. There is no field for the executable; that is fixed by the agent's `--claude` flag.

### Hooks

`POST /v1/hooks` takes `{"event","session_id","transcript_path","cwd","message","clawsh_session_id","pid"}` (`message` and `clawsh_session_id` optional). With a `clawsh_session_id` matching a managed session, the event sets its status: `UserPromptSubmit` → `working`, `Stop` and `SessionStart` → `idle`, `Notification` → `needs_input`, `SessionEnd` → unchanged. Events without a known `clawsh_session_id` answer `202` and are ignored.

### External sessions

Claude sessions the agent doesn't own, announced by `clawsh mcp` (see [Claude Code plugin](Plugin.md)). They're listed only; you can't attach to them or kill them.

`PUT /v1/external/{id}` takes `{"name","dir","pid"}`, all optional; `name` defaults to the basename of `dir`. The caller picks the `{id}`: 1–64 characters of `[0-9a-zA-Z_-]`. The call is an upsert, and each one renews a lease. The agent forgets entries not renewed within 90 s.

```json
{ "id": "aecd9193be8d78aa", "name": "api", "dir": "/home/alvaro/src/api", "pid": 5120,
  "created": "2026-10-02T02:10:39Z", "seen": "2026-10-02T02:11:09Z" }
```

### Past sessions

`GET /v1/sessions?filter=past` lists the Claude Code conversations recorded on the agent's machine that no session of the agent is running. They're read from Claude Code's own history: `$CLAUDE_CONFIG_DIR/projects` when that variable is set, else `~/.claude/projects` (`%USERPROFILE%\.claude\projects` on Windows). Each `<project>/<id>.jsonl` there is one conversation; the newest 50 by last activity (the file's mtime) are scanned. The scan is cached for 5 s. A missing or unreadable history folder gives `[]` (the agent logs why).

A past session has the [session](#session) shape with `status: "past"` and `origin: "history"`:

```json
{ "id": "4f1c2a9e-8d0b-4c1e-9a77-0e5b3c2d1f00", "name": "api", "title": "Fix the parser",
  "dir": "/home/alvaro/src/api", "branch": "main", "created": "2026-12-09T18:02:11Z",
  "status": "past", "origin": "history", "viewers": 0, "pid": 0,
  "claude_session_id": "4f1c2a9e-8d0b-4c1e-9a77-0e5b3c2d1f00",
  "transcript": "/home/alvaro/.claude/projects/-home-alvaro-src-api/4f1c2a9e-8d0b-4c1e-9a77-0e5b3c2d1f00.jsonl" }
```

`id` is Claude's session id (not a clawsh id). `created` is the last activity. `title` is Claude Code's generated title, else the first message you typed (newlines become spaces, cut to 120 characters). `dir` and `branch` are the folder and git branch the conversation ran in, and `dir_missing: true` marks a folder that no longer exists. `name` is the clawsh session name it ran under, when the agent still holds that (exited) session.

To continue one, `POST /v1/sessions` with `resume` set to its id or a unique prefix: `{"resume": "4f1c", "name": "api", "cols": 120, "rows": 40}`. The agent runs `claude --resume <id>` followed by any `args`, in the recorded folder, so `dir` must be left out. `name` defaults to the clawsh name it ran under, else the folder's name. Answers:

| Status | When |
|---|---|
| `201` | The new [session](#session), with `args: ["--resume", "<id>", ...]` |
| `404` | No past session with that id or prefix |
| `409` | The prefix matches more than one, or the conversation is running in a session (attach that one instead) |
| `400` | `dir` was given, or the recorded folder no longer exists |

An agent older than past sessions ignores `filter` (it answers its live sessions) and `resume` (it would start a new conversation in its home folder). So clients keep only `status: "past"` entries, and `clawsh resume` checks that the id is listed before creating.

## Attach WebSocket

- **Binary frames** carry raw terminal bytes in both directions.
- **Text frames** carry JSON control messages:

| `type` | Direction | Fields |
|---|---|---|
| `resize` | hub → agent | `cols`, `rows` |
| `exit` | agent → hub | `code` |

On connect the agent sends the scrollback as binary, then live output. When the process ends it sends `exit` and closes normally. The agent pings every 20 s and drops a client silent for 60 s.
