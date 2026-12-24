// Package api holds the wire types shared by the agent and the hub.
//
// Transport:
//   - REST (JSON) for session lifecycle: /v1/health, /v1/sessions, /v1/sessions/{id}
//     GET /v1/sessions?filter=live|past|all: live (default) is what the agent
//     holds; past is the Claude Code conversations recorded on the machine
//     that no held session runs (Status StatusPast); all is live then past.
//     POST /v1/sessions with CreateRequest.Resume continues a past one.
//   - REST (JSON) for the folders sessions were started in: GET /v1/dirs/recent
//   - REST (JSON) for external sessions (claude started outside clawsh, announced
//     by `clawsh mcp`): GET /v1/external, PUT/DELETE /v1/external/{id}
//   - REST (JSON) for Claude Code hook events (posted by `clawsh hook`):
//     POST /v1/hooks -> 204 applied, 202 ignored, 400 bad JSON
//   - WebSocket for attach: /v1/sessions/{id}/attach
//     binary frames = raw terminal bytes (both directions)
//     text frames   = JSON Control messages
//
// Auth: every endpoint except /v1/health requires "Authorization: Bearer <token>".
package api

import "time"

type Health struct {
	Host    string `json:"host"`
	OS      string `json:"os"`
	Version string `json:"version"`
}

type Status string

const (
	StatusRunning Status = "running"
	StatusExited  Status = "exited"
	// Hook-driven states (POST /v1/hooks). A live session stays "running"
	// until its first hook; an exited one stays "exited".
	StatusWorking    Status = "working"
	StatusIdle       Status = "idle"
	StatusNeedsInput Status = "needs_input"
	StatusGone       Status = "gone" // only used for external sessions
	// StatusPast is a conversation recorded in Claude Code's history that no
	// session runs; only listed with ?filter=past or all.
	StatusPast Status = "past"
)

// Live reports whether a session in this status still has a claude process.
func (s Status) Live() bool { return s != StatusExited && s != StatusGone && s != StatusPast }

const (
	OriginManaged = "managed"
	OriginHistory = "history" // a past session, read from Claude Code's history
)

// Filters for GET /v1/sessions?filter=.
const (
	FilterLive = "live"
	FilterPast = "past"
	FilterAll  = "all"
)

type Session struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Dir      string    `json:"dir"`
	Args     []string  `json:"args,omitempty"`
	Pid      int       `json:"pid"`
	Created  time.Time `json:"created"`
	Status   Status    `json:"status"`
	ExitCode *int      `json:"exit_code,omitempty"`
	Viewers  int       `json:"viewers"`

	Origin          string     `json:"origin"` // OriginManaged for agent-spawned sessions
	ClaudeSessionID string     `json:"claude_session_id,omitempty"`
	Transcript      string     `json:"transcript,omitempty"`
	LastEvent       *time.Time `json:"last_event,omitempty"` // last hook received

	// Past sessions only (Status StatusPast): ID and ClaudeSessionID are the
	// claude session id, Name is the clawsh name it ran under (if any),
	// Created is the transcript's mtime (last activity).
	Title      string `json:"title,omitempty"`       // Claude's title, else the first prompt
	Branch     string `json:"branch,omitempty"`      // git branch it ran on
	DirMissing bool   `json:"dir_missing,omitempty"` // Dir no longer exists: cannot be resumed
}

// HookEvent is the body of POST /v1/hooks, built by `clawsh hook <Event>` from
// Claude Code's hook JSON on stdin. ClawshSessionID comes from the
// CLAWSH_SESSION_ID env of a session the agent spawned; Pid is the hook
// command's parent (the claude process).
type HookEvent struct {
	Event           string `json:"event"`
	SessionID       string `json:"session_id"`
	TranscriptPath  string `json:"transcript_path"`
	Cwd             string `json:"cwd"`
	Message         string `json:"message,omitempty"` // Notification only
	ClawshSessionID string `json:"clawsh_session_id,omitempty"`
	Pid             int    `json:"pid"`
}

// RecentDirs answers GET /v1/dirs/recent.
type RecentDirs struct {
	Dirs []string `json:"dirs"` // absolute paths, most recent first; never null
}

// DirList answers GET /v1/dirs/list?path=<p>: the immediate subfolders of one
// folder on the agent's machine, for a folder picker. Only folder names are
// returned, never files.
type DirList struct {
	Path   string   `json:"path"`   // absolute, resolved folder ("" or "~" in the query is the home folder)
	Parent string   `json:"parent"` // its parent; "" at a filesystem root
	Dirs   []string `json:"dirs"`   // subfolder names, sorted case-insensitively, at most 1000; never null
}

type CreateRequest struct {
	Name string   `json:"name,omitempty"`
	Dir  string   `json:"dir,omitempty"`  // defaults to the agent user's home; "~" is expanded on the agent
	Args []string `json:"args,omitempty"` // extra args for claude, e.g. ["--resume"]
	Cols int      `json:"cols,omitempty"`
	Rows int      `json:"rows,omitempty"`
	// Workspace asks the agent to mark Dir as a clawsh workspace by writing a
	// .clawsh file in it, once; an existing file is never touched.
	Workspace bool `json:"workspace,omitempty"`
	// Resume continues a past session: its claude session id or a unique
	// prefix. The agent runs claude --resume <id> [Args...] in the folder the
	// conversation ran in, so Dir must be empty.
	Resume string `json:"resume,omitempty"`
}

// External is a Claude Code session the agent does not own: claude was
// started in a plain terminal and its `clawsh mcp` stub announced it. It is
// listed but cannot be attached or killed through clawsh. Entries are a lease:
// the announcer re-sends PUT periodically and the agent forgets entries not
// renewed within its TTL.
type External struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Dir     string    `json:"dir"`
	Pid     int       `json:"pid"` // the claude process (parent of the announcer)
	Created time.Time `json:"created"`
	Seen    time.Time `json:"seen"`
}

type AnnounceRequest struct {
	Name string `json:"name,omitempty"`
	Dir  string `json:"dir,omitempty"`
	Pid  int    `json:"pid,omitempty"`
}

type ControlType string

const (
	ControlResize ControlType = "resize" // hub -> agent
	ControlExit   ControlType = "exit"   // agent -> hub: session process ended
)

type Control struct {
	Type ControlType `json:"type"`
	Cols int         `json:"cols,omitempty"`
	Rows int         `json:"rows,omitempty"`
	Code *int        `json:"code,omitempty"`
}

type Error struct {
	Error string `json:"error"`
}

// HostOverview is one configured host as the hub sees it: health and
// sessions, or why it could not be reached. Tokens are never included.
type HostOverview struct {
	Name     string    `json:"name"`
	URL      string    `json:"url"`
	Online   bool      `json:"online"`
	Health   *Health   `json:"health,omitempty"`
	Error    string    `json:"error,omitempty"`
	Sessions []Session `json:"sessions"`
}

// Overview is the payload of the web UI's "overview" event.
// ConfigError is set while hosts.toml doesn't parse; Hosts then holds the
// last hosts that did.
type Overview struct {
	Version     string         `json:"version"` // the hub's clawsh version
	ConfigPath  string         `json:"config_path"`
	ConfigError string         `json:"config_error,omitempty"`
	Hosts       []HostOverview `json:"hosts"`
}
