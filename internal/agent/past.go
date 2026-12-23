package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/varogonz95/clawsh/internal/api"
)

const (
	// maxPast caps how many transcripts are parsed and listed.
	maxPast = 50
	// pastHead is the longest transcript line parsed for a title and folder;
	// longer lines (a pasted file, a big snapshot) are skipped.
	pastHead = 64 << 10
	// pastRead is how much of a transcript is read at most, skipped lines
	// included.
	pastRead = 1 << 20
	// maxTitle is the title length in runes.
	maxTitle = 120
)

// pastTTL is how long a scan of the history is reused. A var so tests
// can shorten it.
var pastTTL = 5 * time.Second

// ClaudeProjectsDir is where Claude Code keeps its conversations:
// $CLAUDE_CONFIG_DIR/projects, else <home>/.claude/projects.
func ClaudeProjectsDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}

// pastEntry is one conversation found in Claude Code's history.
type pastEntry struct {
	id, title, dir, branch, transcript string
	dirExists                          bool
	updated                            time.Time
}

// pastScan is the result of one scan of the history, newest first.
type pastScan struct {
	entries []pastEntry
	total   int    // transcripts found before the cap
	err     string // why the history could not be read
}

// pastCache holds the last scan of the history. It never holds enrichment
// from held sessions, so liveness is never stale.
type pastCache struct {
	dir  string     // "" means ClaudeProjectsDir()
	mu   sync.Mutex // held across the scan: one scan at a time
	at   time.Time
	scan pastScan
}

func (c *pastCache) get() pastScan {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || time.Since(c.at) >= pastTTL {
		root := c.dir
		if root == "" {
			root = ClaudeProjectsDir()
		}
		c.scan = scanHistory(root)
		c.at = time.Now()
		if c.scan.err != "" {
			log.Printf("past sessions: %s", c.scan.err)
		}
	}
	return c.scan
}

type transcript struct {
	id, path string
	mod      time.Time
}

// scanHistory lists the transcripts one folder below root, newest first,
// and parses the head of at most maxPast of them. A missing or
// unreadable root is reported in err, never as a failure.
func scanHistory(root string) pastScan {
	var out pastScan
	projects, err := os.ReadDir(root)
	if err != nil {
		out.err = err.Error()
		return out
	}
	var all []transcript
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		dir := filepath.Join(root, p.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			name := f.Name()
			if f.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			fi, err := f.Info()
			if err != nil || fi.Size() == 0 {
				continue
			}
			all = append(all, transcript{
				id: strings.TrimSuffix(name, ".jsonl"), path: filepath.Join(dir, name), mod: fi.ModTime(),
			})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].mod.After(all[j].mod) })
	out.total = len(all)
	for _, t := range all {
		if len(out.entries) == maxPast {
			break
		}
		title, dir, branch, ok := parseHead(t.path)
		if !ok {
			continue
		}
		e := pastEntry{id: t.id, title: title, dir: dir, branch: branch, updated: t.mod, transcript: t.path}
		if dir != "" {
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				e.dirExists = true
			}
		}
		out.entries = append(out.entries, e)
	}
	return out
}

// headLine is the part of a transcript line the scan reads.
type headLine struct {
	Type        string          `json:"type"`
	AITitle     string          `json:"aiTitle"`
	Cwd         string          `json:"cwd"`
	GitBranch   string          `json:"gitBranch"`
	IsSidechain bool            `json:"isSidechain"`
	Message     json.RawMessage `json:"message"`
}

// parseHead reads the head of a transcript (at most pastRead bytes) for its
// title, folder and branch, skipping lines longer than pastHead. ok is false
// when no line read is a JSON object.
func parseHead(path string) (title, dir, branch string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", "", false
	}
	defer f.Close()
	r := bufio.NewReader(io.LimitReader(f, pastRead))
	var aiTitle, userTitle string
	haveCwd := false
	for {
		line, long, err := readLine(r, pastHead)
		var l headLine
		if !long && json.Unmarshal(line, &l) == nil {
			ok = true
			if !haveCwd && l.Cwd != "" {
				dir, branch, haveCwd = l.Cwd, l.GitBranch, true
			}
			switch {
			case l.Type == "ai-title" && aiTitle == "" && l.AITitle != "":
				aiTitle = l.AITitle
			case l.Type == "user" && userTitle == "" && !l.IsSidechain:
				userTitle = userText(l.Message)
			}
			if aiTitle != "" && haveCwd && branch != "" {
				break
			}
		}
		if err != nil {
			break
		}
	}
	title = aiTitle
	if title == "" {
		title = userTitle
	}
	return cleanTitle(title), dir, branch, ok
}

// readLine reads one line from r. A line longer than max is read to its end
// but not kept: long is true and line is empty. err is r's error (io.EOF at
// the end), which can come with a last line that has no newline.
func readLine(r *bufio.Reader, max int) (line []byte, long bool, err error) {
	for {
		chunk, err := r.ReadSlice('\n')
		if !long {
			if len(line)+len(chunk) > max {
				long, line = true, nil
			} else {
				line = append(line, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, long, err
	}
}

// userText is a user message's content when it is plain text typed by the
// person, not a <command-name> or <system-reminder> wrapper.
func userText(raw json.RawMessage) string {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	var s string
	if json.Unmarshal(m.Content, &s) != nil || strings.HasPrefix(strings.TrimSpace(s), "<") {
		return ""
	}
	return s
}

func cleanTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxTitle {
		s = string([]rune(s)[:maxTitle])
	}
	return s
}

// Past lists the conversations in Claude Code's history that no session of
// this agent runs, newest first, as StatusPast sessions.
func (m *Manager) Past() []api.Session {
	out := []api.Session{}
	byClaude := m.byClaudeID()
	for _, e := range m.past.get().entries {
		held, ok := byClaude[e.id]
		if ok && held.Status.Live() {
			continue // listed as the live session that runs it
		}
		out = append(out, api.Session{
			ID: e.id, Name: held.Name, Dir: e.dir, Created: e.updated, Status: api.StatusPast,
			Origin: api.OriginHistory, ClaudeSessionID: e.id, Transcript: e.transcript,
			Title: e.title, Branch: e.branch, DirMissing: !e.dirExists,
		})
	}
	return out
}

// byClaudeID maps claude session ids to the held sessions running them; a
// newer session wins over an older one holding the same id.
func (m *Manager) byClaudeID() map[string]api.Session {
	out := map[string]api.Session{}
	for _, s := range m.List() { // oldest first
		if s.ClaudeSessionID != "" {
			out[s.ClaudeSessionID] = s
		}
	}
	return out
}

// resolveResume turns CreateRequest.Resume (a claude session id or unique
// prefix) into the folder and args to start claude with, and the clawsh
// name it ran under.
func (m *Manager) resolveResume(id string) (dir, name string, args []string, err error) {
	var match *pastEntry
	entries := m.past.get().entries
	for i := range entries {
		if entries[i].id == id {
			match = &entries[i]
			break
		}
		if strings.HasPrefix(entries[i].id, id) {
			if match != nil {
				return "", "", nil, fmt.Errorf("past session %w", ErrAmbiguous)
			}
			match = &entries[i]
		}
	}
	if id == "" || match == nil {
		return "", "", nil, fmt.Errorf("past session %q: %w", id, ErrNotFound)
	}
	held, ok := m.byClaudeID()[match.id]
	if ok && held.Status.Live() {
		return "", "", nil, fmt.Errorf("%w as session %s; attach it instead", ErrAlreadyLive, held.ID)
	}
	if fi, err := os.Stat(match.dir); match.dir == "" || err != nil || !fi.IsDir() {
		return "", "", nil, fmt.Errorf("dir %q %w", match.dir, ErrDirGone)
	}
	return match.dir, held.Name, []string{"--resume", match.id}, nil
}
