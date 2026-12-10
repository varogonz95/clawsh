// Package api holds the wire types shared by the agent and the hub.
//
// Transport:
//   - REST (JSON) for session lifecycle: /v1/health, /v1/sessions, /v1/sessions/{id}
//   - REST (JSON) for the folders sessions were started in: GET /v1/dirs/recent
//   - REST (JSON) for ended Claude Code conversations: GET /v1/resumable,
//     POST /v1/resumable/{id}/resume -> 201 session, 404 unknown id,
//     409 ambiguous prefix or already live, 400 folder gone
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
)

// Live reports whether a session in this status still has a claude process.
func (s Status) Live() bool { return s != StatusExited && s != StatusGone }

const OriginManaged = "managed"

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

// Resumable is a Claude Code conversation recorded on the agent's machine
// (<claude config>/projects/<slug>/<id>.jsonl) that can be continued with
// `claude --resume <id>`.
type Resumable struct {
	ID         string    `json:"id"` // claude session id = transcript file name
	Title      string    `json:"title,omitempty"`
	Dir        string    `json:"dir,omitempty"`
	DirExists  bool      `json:"dir_exists"`
	Branch     string    `json:"branch,omitempty"`
	Updated    time.Time `json:"updated"` // transcript mtime
	Bytes      int64     `json:"bytes"`
	Transcript string    `json:"transcript"`           // absolute path of the .jsonl
	Name       string    `json:"name,omitempty"`       // clawsh session name, when clawsh ran it
	SessionID  string    `json:"session_id,omitempty"` // clawsh session holding this conversation
	Live       bool      `json:"live"`
}

// ResumableList answers GET /v1/resumable.
type ResumableList struct {
	Sessions []Resumable `json:"sessions"` // newest activity first; never null
	Total    int         `json:"total"`    // transcripts found before the cap
	Error    string      `json:"error,omitempty"`
}

// ResumeRequest is the (optional) body of POST /v1/resumable/{id}/resume.
type ResumeRequest struct {
	Name string `json:"name,omitempty"`
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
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
