package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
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
	// maxResumable caps how many transcripts are parsed and listed.
	maxResumable = 50
	// resumableHead is how much of a transcript is read for its title and folder.
	resumableHead = 64 << 10
	// maxTitle is the title length in runes.
	maxTitle = 120
)

// resumableTTL is how long a scan of the history is reused. A var so tests
// can shorten it.
var resumableTTL = 5 * time.Second

// ClaudeProjectsDir is where Claude Code keeps its conversations:
// $CLAUDE_CONFIG_DIR/projects, else <home>/.claude/projects.
func ClaudeProjectsDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "projects")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects")
}

// resumableCache holds the last scan of the history. It never holds
// enrichment from live sessions, so Live is never stale.
type resumableCache struct {
	dir  string     // "" means ClaudeProjectsDir()
	mu   sync.Mutex // held across the scan: one scan at a time
	at   time.Time
	list api.ResumableList
}

func (c *resumableCache) get() api.ResumableList {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || time.Since(c.at) >= resumableTTL {
		root := c.dir
		if root == "" {
			root = ClaudeProjectsDir()
		}
		c.list = scanResumable(root)
		c.at = time.Now()
	}
	return c.list
}

type transcript struct {
	id, path string
	mod      time.Time
	size     int64
}

// scanResumable lists the transcripts one folder below root, newest first,
// and parses the head of at most maxResumable of them. A missing or
// unreadable root is reported in Error, never as a failure.
func scanResumable(root string) api.ResumableList {
	out := api.ResumableList{Sessions: []api.Resumable{}}
	projects, err := os.ReadDir(root)
	if err != nil {
		out.Error = err.Error()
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
				id: strings.TrimSuffix(name, ".jsonl"), path: filepath.Join(dir, name),
				mod: fi.ModTime(), size: fi.Size(),
			})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].mod.After(all[j].mod) })
	out.Total = len(all)
	for _, t := range all {
		if len(out.Sessions) == maxResumable {
			break
		}
		title, dir, branch, ok := parseHead(t.path)
		if !ok {
			continue
		}
		r := api.Resumable{
			ID: t.id, Title: title, Dir: dir, Branch: branch,
			Updated: t.mod, Bytes: t.size, Transcript: t.path,
		}
		if dir != "" {
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				r.DirExists = true
			}
		}
		out.Sessions = append(out.Sessions, r)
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

// parseHead reads the first resumableHead bytes of a transcript. ok is false
// when no line is a JSON object.
func parseHead(path string) (title, dir, branch string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(io.LimitReader(f, resumableHead))
	sc.Buffer(make([]byte, 0, 4096), resumableHead)
	var aiTitle, userTitle string
	haveCwd := false
	for sc.Scan() {
		var l headLine
		if json.Unmarshal(sc.Bytes(), &l) != nil {
			continue
		}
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
	title = aiTitle
	if title == "" {
		title = userTitle
	}
	return cleanTitle(title), dir, branch, ok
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

// Resumable lists the conversations in Claude Code's history, newest first,
// marking those a session of this agent holds.
func (m *Manager) Resumable() api.ResumableList {
	list := m.resum.get()
	out := list
	out.Sessions = make([]api.Resumable, len(list.Sessions))
	copy(out.Sessions, list.Sessions)
	byClaude := map[string]api.Session{}
	for _, s := range m.List() {
		if s.ClaudeSessionID == "" {
			continue
		}
		// List is oldest first: a newer session holding the same id wins.
		byClaude[s.ClaudeSessionID] = s
	}
	for i := range out.Sessions {
		if s, ok := byClaude[out.Sessions[i].ID]; ok {
			out.Sessions[i].Name = s.Name
			out.Sessions[i].SessionID = s.ID
			out.Sessions[i].Live = s.Status.Live()
		}
	}
	return out
}

// Resume starts a session that continues a recorded conversation: claude
// --resume <id> in the folder it ran in. id is a full id or a unique prefix.
func (m *Manager) Resume(id string, req api.ResumeRequest) (*Session, error) {
	e, err := findResumable(m.Resumable().Sessions, id)
	if err != nil {
		return nil, err
	}
	if e.Live {
		return nil, fmt.Errorf("%w as session %s; attach it instead", ErrAlreadyLive, e.SessionID)
	}
	if e.Dir == "" {
		return nil, fmt.Errorf("dir %q %w", e.Dir, ErrDirGone)
	}
	if fi, err := os.Stat(e.Dir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("dir %q %w", e.Dir, ErrDirGone)
	}
	name := req.Name
	if name == "" {
		name = e.Name
	}
	return m.Create(api.CreateRequest{
		Name: name, Dir: e.Dir, Args: []string{"--resume", e.ID},
		Cols: req.Cols, Rows: req.Rows,
	})
}

func findResumable(list []api.Resumable, id string) (api.Resumable, error) {
	var match *api.Resumable
	for i := range list {
		if list[i].ID == id {
			return list[i], nil
		}
		if id != "" && strings.HasPrefix(list[i].ID, id) {
			if match != nil {
				return api.Resumable{}, ErrAmbiguous
			}
			match = &list[i]
		}
	}
	if match == nil {
		return api.Resumable{}, ErrNotFound
	}
	return *match, nil
}
