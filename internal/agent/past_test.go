package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varogonz95/clawsh/internal/api"
)

// writeTranscript writes a .jsonl under root/project with the given lines and mtime.
func writeTranscript(t *testing.T, root, project, id string, mod time.Time, lines ...string) string {
	t.Helper()
	dir := filepath.Join(root, project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, id+".jsonl")
	body := strings.Join(lines, "\n")
	if len(lines) > 0 {
		body += "\n"
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
	return p
}

func jsonStr(s string) string { return fmt.Sprintf("%q", s) }

func TestPastScan(t *testing.T) {
	root := t.TempDir()
	live := t.TempDir()
	gone := filepath.Join(t.TempDir(), "removed")
	now := time.Now().Truncate(time.Second)

	writeTranscript(t, root, "-home-u-api", "aaaa", now.Add(-1*time.Minute),
		`{"type":"user","isSidechain":true,"message":{"content":"side"}}`,
		`{"type":"user","message":{"content":"<command-name>x</command-name>"}}`,
		`not json at all`,
		`{"type":"user","cwd":`+jsonStr(live)+`,"gitBranch":"main","message":{"content":"first\nline"}}`,
	)
	writeTranscript(t, root, "-home-u-web", "bbbb", now,
		`{"type":"system","cwd":`+jsonStr(gone)+`,"gitBranch":"dev"}`,
		`{"type":"user","message":{"content":"ignored, ai-title wins"}}`,
		`{"type":"ai-title","aiTitle":"Fix the parser"}`,
	)
	writeTranscript(t, root, "-home-u-web", "cccc", now.Add(time.Minute)) // zero bytes
	writeTranscript(t, root, "-home-u-web", "dddd", now.Add(time.Minute), "not json")
	long := strings.Repeat("é", maxTitle+10)
	writeTranscript(t, root, "-home-u-web", "eeee", now.Add(-2*time.Minute),
		`{"type":"user","cwd":`+jsonStr(live)+`,"message":{"content":`+jsonStr(long)+`}}`)
	for i := 0; i < maxPast; i++ {
		writeTranscript(t, root, "-filler", fmt.Sprintf("f%03d", i), now.Add(-time.Hour-time.Duration(i)*time.Second),
			`{"type":"user","cwd":`+jsonStr(live)+`,"message":{"content":"filler"}}`)
	}
	if err := os.WriteFile(filepath.Join(root, "stray.jsonl"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err) // not one level down: ignored
	}

	scan := scanHistory(root)
	if scan.err != "" {
		t.Fatalf("error = %q", scan.err)
	}
	// cccc (empty) is not counted; dddd counts but is skipped when parsed.
	if want := maxPast + 4; scan.total != want {
		t.Fatalf("total = %d, want %d", scan.total, want)
	}

	got := NewManager(Options{Command: "/bin/sh", ProjectsDir: root}).Past()
	if len(got) != maxPast {
		t.Fatalf("len = %d, want %d", len(got), maxPast)
	}
	ids := []string{}
	for _, e := range got[:4] {
		ids = append(ids, e.ID)
	}
	if strings.Join(ids, ",") != "bbbb,aaaa,eeee,f000" {
		t.Fatalf("order = %v", ids)
	}
	b, a, e := got[0], got[1], got[2]
	if b.Title != "Fix the parser" || b.Dir != gone || b.Branch != "dev" || !b.DirMissing {
		t.Fatalf("bbbb = %+v", b)
	}
	if a.Title != "first line" || a.Dir != live || a.Branch != "main" || a.DirMissing {
		t.Fatalf("aaaa = %+v", a)
	}
	if a.Status != api.StatusPast || a.Origin != api.OriginHistory || a.ClaudeSessionID != "aaaa" ||
		!filepath.IsAbs(a.Transcript) || !a.Created.Equal(now.Add(-time.Minute)) {
		t.Fatalf("aaaa meta = %+v", a)
	}
	if n := len([]rune(e.Title)); n != maxTitle {
		t.Fatalf("title runes = %d", n)
	}

	missing := scanHistory(filepath.Join(root, "nope"))
	if len(missing.entries) != 0 || missing.err == "" {
		t.Fatalf("missing root = %+v", missing)
	}
	if p := NewManager(Options{ProjectsDir: filepath.Join(root, "nope")}).Past(); p == nil || len(p) != 0 {
		t.Fatalf("missing root Past = %#v, want empty non-nil", p)
	}
}

func TestPastCache(t *testing.T) {
	old := pastTTL
	pastTTL = 200 * time.Millisecond
	t.Cleanup(func() { pastTTL = old })

	root := t.TempDir()
	line := `{"type":"user","cwd":` + jsonStr(root) + `,"message":{"content":"hi"}}`
	writeTranscript(t, root, "p", "one", time.Now(), line)
	m := NewManager(Options{ProjectsDir: root})
	start := time.Now()
	if n := len(m.Past()); n != 1 {
		t.Fatalf("first = %d", n)
	}
	writeTranscript(t, root, "p", "two", time.Now(), line)
	n := len(m.Past())
	if time.Since(start) < pastTTL && n != 1 {
		t.Fatalf("inside TTL = %d, want the cached 1", n)
	}
	time.Sleep(pastTTL)
	if n := len(m.Past()); n != 2 {
		t.Fatalf("after TTL = %d, want 2", n)
	}
}

func TestClaudeProjectsDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join("x", "cfg"))
	if got := ClaudeProjectsDir(); got != filepath.Join("x", "cfg", "projects") {
		t.Fatalf("got %q", got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home, _ := os.UserHomeDir()
	if got := ClaudeProjectsDir(); got != filepath.Join(home, ".claude", "projects") {
		t.Fatalf("got %q", got)
	}
}

// A line longer than pastHead (a pasted file in the first prompt, a big
// snapshot) is skipped, and the lines after it still give the title and folder.
func TestParseHeadSkipsLongLines(t *testing.T) {
	root := t.TempDir()
	work := t.TempDir()
	huge := strings.Repeat("x", 3*pastHead)
	p := writeTranscript(t, root, "-proj", "llll", time.Now(),
		`{"type":"user","cwd":`+jsonStr(work)+`,"message":{"content":`+jsonStr(huge)+`}}`,
		`{"type":"user","cwd":`+jsonStr(work)+`,"gitBranch":"main","message":{"content":"short prompt"}}`,
		`{"type":"ai-title","aiTitle":"Big paste"}`,
	)
	title, dir, branch, ok := parseHead(p)
	if !ok || title != "Big paste" || dir != work || branch != "main" {
		t.Fatalf("parseHead = %q %q %q %v", title, dir, branch, ok)
	}

	// Only an over-long line: not a usable conversation.
	only := writeTranscript(t, root, "-proj", "mmmm", time.Now(),
		`{"type":"user","cwd":`+jsonStr(work)+`,"message":{"content":`+jsonStr(huge)+`}}`)
	if _, _, _, ok := parseHead(only); ok {
		t.Fatal("ok for a transcript with only an over-long line")
	}

	// A last line with no newline is still read.
	noNL := filepath.Join(root, "-proj", "nnnn.jsonl")
	if err := os.WriteFile(noNL, []byte(`{"type":"ai-title","aiTitle":"Tail"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if title, _, _, ok := parseHead(noNL); !ok || title != "Tail" {
		t.Fatalf("no newline: %q %v", title, ok)
	}
}
