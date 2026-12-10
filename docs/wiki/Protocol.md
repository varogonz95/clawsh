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
| `GET` | `/v1/sessions` | Array of sessions, oldest first |
| `POST` | `/v1/sessions` | Create a session. Body: `name`, `dir`, `args`, `cols`, `rows`, `workspace` (bool: write a `.clawsh` marker file in `dir` unless one exists; a write failure is logged and does not fail the session) |
| `DELETE` | `/v1/sessions/{id}` | Stop and remove a session |
| `GET` | `/v1/sessions/{id}/attach` | WebSocket upgrade |
| `GET` | `/v1/dirs/recent` | `{"dirs":[...]}`: folders sessions were started in, most recent first (at most 20), without folders that no longer exist; `[]` when the agent keeps no history |
| `GET` | `/v1/dirs/list?path=<p>` | `{"path":...,"parent":...,"dirs":[...]}`: the immediate subfolders of one folder, for a folder picker. `path` empty or `~` is the agent user's home, `~/x` is expanded. `path` is the absolute folder, `parent` its parent (`""` at a filesystem root), `dirs` the subfolder names (not paths; dot-folders and symlinks to folders included, files never), sorted case-insensitively, at most 1000, never null. 400 if the path does not exist or is not a folder, 403 if it is unreadable |
| `GET` | `/v1/external` | Array of external sessions, oldest first |
| `PUT` | `/v1/external/{id}` | Announce or renew an external session |
| `DELETE` | `/v1/external/{id}` | Withdraw an external session |
| `POST` | `/v1/hooks` | Report a Claude Code hook event (`204` applied, `202` ignored, `400` bad JSON) |
| `GET` | `/v1/resumable` | Ended Claude Code conversations on the machine (see [Resumable sessions](#resumable-sessions)) |
| `POST` | `/v1/resumable/{id}/resume` | Start a session that continues one; `201` with the new session |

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

### Resumable sessions

`GET /v1/resumable` lists the conversations Claude Code recorded on the agent's machine, read from its own history: `$CLAUDE_CONFIG_DIR/projects` when that variable is set, else `~/.claude/projects` (`%USERPROFILE%\.claude\projects` on Windows). Each `<project>/<id>.jsonl` there is one conversation; the newest 50 by last activity (the file's mtime) are returned, and `total` counts all of them. The list is cached for 5 s. A missing or unreadable history folder is not an error: `sessions` is `[]` and `error` says why.

```json
{
  "sessions": [
    { "id": "4f1c2a9e-8d0b-4c1e-9a77-0e5b3c2d1f00", "title": "Fix the parser",
      "dir": "/home/alvaro/src/api", "dir_exists": true, "branch": "main",
      "updated": "2026-12-09T18:02:11Z", "bytes": 48213,
      "transcript": "/home/alvaro/.claude/projects/-home-alvaro-src-api/4f1c2a9e-8d0b-4c1e-9a77-0e5b3c2d1f00.jsonl",
      "name": "api", "session_id": "815856a6", "live": false }
  ],
  "total": 132
}
```

`title` is Claude Code's generated title, else the first message you typed (newlines become spaces, cut to 120 characters). `dir` and `branch` are the folder and git branch the conversation ran in. `name`, `session_id` and `live` appear when a session this agent holds is running that conversation (known from its [hooks](#hooks)); `live` is `true` while it still runs.

`POST /v1/resumable/{id}/resume` starts `claude --resume <id>` in the recorded `dir`. `{id}` is the full id or a unique prefix of it (these ids are Claude's, not clawsh session ids). The body is optional: `{"name","cols","rows"}`; `name` defaults to the session name clawsh gave the conversation, else the folder's name. Answers:

| Status | When |
|---|---|
| `201` | The new [session](#session), with `args: ["--resume", "<id>"]` |
| `404` | No conversation with that id or prefix |
| `409` | The prefix matches more than one, or the conversation is live in a session (attach that one instead) |
| `400` | The recorded folder no longer exists |

## Attach WebSocket

- **Binary frames** carry raw terminal bytes in both directions.
- **Text frames** carry JSON control messages:

| `type` | Direction | Fields |
|---|---|---|
| `resize` | hub → agent | `cols`, `rows` |
| `exit` | agent → hub | `code` |

On connect the agent sends the scrollback as binary, then live output. When the process ends it sends `exit` and closes normally. The agent pings every 20 s and drops a client silent for 60 s.
