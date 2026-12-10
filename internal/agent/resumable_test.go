package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestResumableScan(t *testing.T) {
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
	for i := 0; i < maxResumable; i++ {
		writeTranscript(t, root, "-filler", fmt.Sprintf("f%03d", i), now.Add(-time.Hour-time.Duration(i)*time.Second),
			`{"type":"user","cwd":`+jsonStr(live)+`,"message":{"content":"filler"}}`)
	}
	if err := os.WriteFile(filepath.Join(root, "stray.jsonl"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err) // not one level down: ignored
	}

	m := NewManager(Options{Command: "/bin/sh", ProjectsDir: root})
	got := m.Resumable()
	if got.Error != "" {
		t.Fatalf("error = %q", got.Error)
	}
	// cccc (empty) is not counted; dddd counts but is skipped when parsed.
	if want := maxResumable + 4; got.Total != want {
		t.Fatalf("total = %d, want %d", got.Total, want)
	}
	if len(got.Sessions) != maxResumable {
		t.Fatalf("len = %d, want %d", len(got.Sessions), maxResumable)
	}
	ids := []string{}
	for _, e := range got.Sessions[:4] {
		ids = append(ids, e.ID)
	}
	if strings.Join(ids, ",") != "bbbb,aaaa,eeee,f000" {
		t.Fatalf("order = %v", ids)
	}
	b, a, e := got.Sessions[0], got.Sessions[1], got.Sessions[2]
	if b.Title != "Fix the parser" || b.Dir != gone || b.Branch != "dev" || b.DirExists {
		t.Fatalf("bbbb = %+v", b)
	}
	if a.Title != "first line" || a.Dir != live || a.Branch != "main" || !a.DirExists {
		t.Fatalf("aaaa = %+v", a)
	}
	if !filepath.IsAbs(a.Transcript) || a.Bytes == 0 || !a.Updated.Equal(now.Add(-time.Minute)) || a.Live {
		t.Fatalf("aaaa meta = %+v", a)
	}
	if n := len([]rune(e.Title)); n != maxTitle {
		t.Fatalf("title runes = %d", n)
	}

	missing := NewManager(Options{ProjectsDir: filepath.Join(root, "nope")}).Resumable()
	if missing.Sessions == nil || len(missing.Sessions) != 0 || missing.Error == "" {
		t.Fatalf("missing root = %+v", missing)
	}
}

func TestResumableCache(t *testing.T) {
	old := resumableTTL
	resumableTTL = 200 * time.Millisecond
	t.Cleanup(func() { resumableTTL = old })

	root := t.TempDir()
	line := `{"type":"user","cwd":` + jsonStr(root) + `,"message":{"content":"hi"}}`
	writeTranscript(t, root, "p", "one", time.Now(), line)
	m := NewManager(Options{ProjectsDir: root})
	start := time.Now()
	if n := len(m.Resumable().Sessions); n != 1 {
		t.Fatalf("first = %d", n)
	}
	writeTranscript(t, root, "p", "two", time.Now(), line)
	n := len(m.Resumable().Sessions)
	if time.Since(start) < resumableTTL && n != 1 {
		t.Fatalf("inside TTL = %d, want the cached 1", n)
	}
	time.Sleep(resumableTTL)
	if n := len(m.Resumable().Sessions); n != 2 {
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
