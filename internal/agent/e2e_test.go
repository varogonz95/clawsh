//go:build !windows

package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/varogonz95/clawsh/internal/agent"
	"github.com/varogonz95/clawsh/internal/api"
	"github.com/varogonz95/clawsh/internal/hub"
)

// End-to-end over real HTTP/WebSocket, with /bin/sh standing in for claude.
func TestCreateAttachEchoExit(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh"})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "secret").Handler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	bad := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "wrong"})
	if _, err := bad.List(ctx); err == nil {
		t.Fatal("expected auth failure with wrong token")
	}

	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "secret"})
	s, err := c.Create(ctx, api.CreateRequest{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	conn, err := c.Dial(ctx, s.ID[:4]) // prefix lookup
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	resize, _ := json.Marshal(api.Control{Type: api.ControlResize, Cols: 100, Rows: 30})
	_ = conn.WriteMessage(websocket.TextMessage, resize)
	_ = conn.WriteMessage(websocket.BinaryMessage, []byte("echo hello-$((40+2))\nexit 3\n"))

	var out strings.Builder
	var code *int
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	for code == nil {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v (output so far: %q)", err, out.String())
		}
		if mt == websocket.BinaryMessage {
			out.Write(data)
			continue
		}
		var ctl api.Control
		if json.Unmarshal(data, &ctl) == nil && ctl.Type == api.ControlExit {
			code = ctl.Code
		}
	}
	if !strings.Contains(out.String(), "hello-42") {
		t.Fatalf("missing command output, got %q", out.String())
	}
	if *code != 3 {
		t.Fatalf("exit code = %d, want 3", *code)
	}

	list, err := c.List(ctx)
	if err != nil || len(list) != 1 || list[0].Status != api.StatusExited {
		t.Fatalf("list after exit = %+v, err %v", list, err)
	}
	if err := c.Kill(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := c.List(ctx); len(list) != 0 {
		t.Fatalf("session not removed: %+v", list)
	}
}

// A second viewer attaching later must get the earlier output replayed.
func TestReplayOnLateAttach(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh"})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "k").Handler())
	defer srv.Close()
	ctx := context.Background()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "k"})

	s, err := c.Create(ctx, api.CreateRequest{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	first, err := c.Dial(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = first.WriteMessage(websocket.BinaryMessage, []byte("echo marker-$((1+1))\n"))
	time.Sleep(500 * time.Millisecond)
	first.Close()

	late, err := c.Dial(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	_ = late.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, data, err := late.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "marker-2") {
		t.Fatalf("replay missing earlier output: %q", data)
	}
}

// External sessions: announce is an upsert, list drops expired leases,
// withdraw removes.
func TestExternalLease(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh", ExternalTTL: time.Second})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "k").Handler())
	defer srv.Close()
	ctx := context.Background()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "k"})

	if _, err := c.Announce(ctx, "bad/id", api.AnnounceRequest{}); err == nil {
		t.Fatal("expected error for invalid id")
	}
	first, err := c.Announce(ctx, "abc", api.AnnounceRequest{Dir: "/src/api", Pid: 7})
	if err != nil || first.Name != "api" {
		t.Fatalf("announce = %+v, %v", first, err)
	}
	time.Sleep(200 * time.Millisecond)
	again, err := c.Announce(ctx, "abc", api.AnnounceRequest{Dir: "/src/api", Pid: 7})
	if err != nil || !again.Created.Equal(first.Created) || !again.Seen.After(first.Seen) {
		t.Fatalf("renew = %+v, %v (first %+v)", again, err, first)
	}
	if _, err := c.Announce(ctx, "def", api.AnnounceRequest{Name: "other"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // "abc" renewed 300ms ago, still live
	if x, _ := c.Externals(ctx); len(x) != 2 || x[0].ID != "abc" {
		t.Fatalf("list = %+v", x)
	}
	if err := c.Withdraw(ctx, "def"); err != nil {
		t.Fatal(err)
	}
	if err := c.Withdraw(ctx, "def"); err == nil {
		t.Fatal("expected not found on second withdraw")
	}
	time.Sleep(1200 * time.Millisecond) // "abc" now past its TTL
	if x, _ := c.Externals(ctx); len(x) != 0 {
		t.Fatalf("expired lease still listed: %+v", x)
	}
	if s, _ := c.List(ctx); len(s) != 0 {
		t.Fatalf("externals leaked into sessions: %+v", s)
	}
}

func TestHookStatus(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh"})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "k").Handler())
	defer srv.Close()
	ctx := context.Background()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "k"})

	sess, err := c.Create(ctx, api.CreateRequest{Dir: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	if sess.Status != api.StatusRunning || sess.Origin != api.OriginManaged {
		t.Fatalf("created = %+v", sess)
	}
	status := func() api.Session {
		l, err := c.List(ctx)
		if err != nil || len(l) != 1 {
			t.Fatalf("list = %+v, %v", l, err)
		}
		return l[0]
	}
	for _, step := range []struct {
		event string
		want  api.Status
	}{
		{"UserPromptSubmit", api.StatusWorking},
		{"Stop", api.StatusIdle},
		{"Notification", api.StatusNeedsInput},
		{"SessionStart", api.StatusIdle},
		{"SessionEnd", api.StatusIdle},
	} {
		err := c.Hook(ctx, api.HookEvent{Event: step.event, SessionID: "claude-1", TranscriptPath: "/t.jsonl", ClawshSessionID: sess.ID})
		if err != nil {
			t.Fatal(err)
		}
		if got := status(); got.Status != step.want {
			t.Fatalf("after %s status = %s, want %s", step.event, got.Status, step.want)
		}
	}
	got := status()
	if got.ClaudeSessionID != "claude-1" || got.Transcript != "/t.jsonl" || got.LastEvent == nil {
		t.Fatalf("hook fields = %+v", got)
	}

	// Events without a (known) managed id are accepted and ignored.
	for _, id := range []string{"", "nope"} {
		if err := c.Hook(ctx, api.HookEvent{Event: "Stop", ClawshSessionID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if status().Status != api.StatusIdle {
		t.Fatal("ignored event changed a session")
	}

	// Bad JSON is a 400; no token is a 401.
	req, _ := http.NewRequest("POST", srv.URL+"/v1/hooks", strings.NewReader("{"))
	req.Header.Set("Authorization", "Bearer k")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 400 {
		t.Fatalf("bad json: %v %v", resp, err)
	}

	// An exited session stays exited whatever arrives later.
	if err := c.Hook(ctx, api.HookEvent{Event: "Stop", ClawshSessionID: sess.ID}); err != nil {
		t.Fatal(err)
	}
	conn, err := c.Dial(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.WriteMessage(websocket.BinaryMessage, []byte("exit 3\n"))
	deadline := time.Now().Add(5 * time.Second)
	for status().Status != api.StatusExited && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	conn.Close()
	if err := c.Hook(ctx, api.HookEvent{Event: "UserPromptSubmit", ClawshSessionID: sess.ID}); err != nil {
		t.Fatal(err)
	}
	if got := status(); got.Status != api.StatusExited || got.ExitCode == nil || *got.ExitCode != 3 {
		t.Fatalf("after exit = %+v", got)
	}
}

func TestRecentDirsEndpoint(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	m := agent.NewManager(agent.Options{Command: "/bin/sh", HistoryFile: filepath.Join(t.TempDir(), "recent-dirs.json")})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "secret").Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := http.Get(srv.URL + "/v1/dirs/recent")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: %d, want 401", resp.StatusCode)
	}

	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "secret"})
	if got, err := c.RecentDirs(ctx); err != nil || got.Dirs == nil || len(got.Dirs) != 0 {
		t.Fatalf("empty history = %#v, %v", got, err)
	}
	for _, d := range []string{a, b} {
		if _, err := c.Create(ctx, api.CreateRequest{Dir: d}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.RecentDirs(ctx)
	if err != nil || !reflect.DeepEqual(got.Dirs, []string{b, a}) {
		t.Fatalf("history = %v, %v; want [%s %s]", got.Dirs, err, b, a)
	}
	os.RemoveAll(a)
	if got, _ := c.RecentDirs(ctx); !reflect.DeepEqual(got.Dirs, []string{b}) {
		t.Fatalf("after delete = %v", got.Dirs)
	}

	// History disabled: empty list, not null.
	m2 := agent.NewManager(agent.Options{Command: "/bin/sh"})
	defer m2.Shutdown()
	srv2 := httptest.NewServer(agent.NewServer(m2, "secret").Handler())
	defer srv2.Close()
	req, _ := http.NewRequest(http.MethodGet, srv2.URL+"/v1/dirs/recent", nil)
	req.Header.Set("Authorization", "Bearer secret")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	body, _ := io.ReadAll(resp2.Body)
	if strings.TrimSpace(string(body)) != `{"dirs":[]}` {
		t.Fatalf("disabled body = %s", body)
	}
}

func TestWorkspaceFile(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh"})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "secret").Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "secret"})

	// omitted or false: no file
	plain := t.TempDir()
	if _, err := c.Create(ctx, api.CreateRequest{Dir: plain}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(plain, ".clawsh")); !os.IsNotExist(err) {
		t.Fatalf("marker without workspace: %v", err)
	}

	// true: written once with the documented content
	dir := filepath.Join(t.TempDir(), `we"ird\dir`)
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(ctx, api.CreateRequest{Dir: dir, Workspace: true}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, ".clawsh"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "# clawsh workspace\nversion = 1\nname = \"we\\\"ird\\\\dir\"\n"; string(got) != want {
		t.Fatalf("content %q, want %q", got, want)
	}
	if fi, _ := os.Stat(filepath.Join(dir, ".clawsh")); fi.Mode().Perm() != 0o644 && os.Getuid() != 0 {
		t.Fatalf("mode %v", fi.Mode())
	}

	// existing file is untouched
	custom := t.TempDir()
	path := filepath.Join(custom, ".clawsh")
	if err := os.WriteFile(path, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Create(ctx, api.CreateRequest{Dir: custom, Workspace: true}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine\n" {
		t.Fatalf("existing file changed: %q", b)
	}
}

func TestWorkspaceReadOnlyFolderStillStarts(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	m := agent.NewManager(agent.Options{Command: "/bin/sh"})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "secret").Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "secret"})
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, err := c.Create(ctx, api.CreateRequest{Dir: dir, Workspace: true}); err != nil {
		t.Fatalf("session should start: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".clawsh")); !os.IsNotExist(err) {
		t.Fatalf("marker written in read-only folder: %v", err)
	}
}

func TestListDirs(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh"})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "secret").Handler())
	defer srv.Close()

	root := t.TempDir()
	for _, d := range []string{"beta", "Alpha", ".hidden", "gamma/inner"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "beta"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	get := func(path, token string) (int, []byte) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/dirs/list?path="+url.QueryEscape(path), nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	list := func(path string) api.DirList {
		code, b := get(path, "secret")
		if code != 200 {
			t.Fatalf("%q: %d %s", path, code, b)
		}
		var out api.DirList
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	got := list(root)
	if want := []string{".hidden", "Alpha", "beta", "gamma", "link"}; !reflect.DeepEqual(got.Dirs, want) {
		t.Fatalf("dirs = %v, want %v", got.Dirs, want)
	}
	if got.Path != root || got.Parent != filepath.Dir(root) {
		t.Fatalf("path/parent = %q/%q", got.Path, got.Parent)
	}
	if empty := list(filepath.Join(root, "beta")); empty.Dirs == nil || len(empty.Dirs) != 0 {
		t.Fatalf("empty folder dirs = %#v, want []", empty.Dirs)
	}
	if code, b := get(filepath.Join(root, "beta"), "secret"); code != 200 || !strings.Contains(string(b), `"dirs":[]`) {
		t.Fatalf("empty folder JSON: %d %s", code, b)
	}
	if fs := list("/"); fs.Parent != "" || fs.Path != "/" {
		t.Fatalf("root: %+v", fs)
	}

	// home: empty, "~" and "~/sub"
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.Mkdir(filepath.Join(home, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "sub", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", "~"} {
		if g := list(p); g.Path != home || !reflect.DeepEqual(g.Dirs, []string{"sub"}) {
			t.Fatalf("%q: %+v", p, g)
		}
	}
	if g := list("~/sub"); g.Path != filepath.Join(home, "sub") || !reflect.DeepEqual(g.Dirs, []string{"deep"}) {
		t.Fatalf("~/sub: %+v", g)
	}

	// errors
	if code, _ := get(filepath.Join(root, "missing"), "secret"); code != 400 {
		t.Fatalf("missing: %d, want 400", code)
	}
	if code, _ := get(filepath.Join(root, "file.txt"), "secret"); code != 400 {
		t.Fatalf("file: %d, want 400", code)
	}
	if code, _ := get(root, ""); code != 401 {
		t.Fatalf("no token: %d, want 401", code)
	}
}

func TestListDirsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, code, err := agent.ListDirs(dir); err == nil || code != http.StatusForbidden {
		t.Fatalf("got %d %v, want 403", code, err)
	}
}

// craftHistory writes Claude Code transcripts under a fresh projects dir and
// returns it. Each entry maps a transcript id to the cwd it records.
func craftHistory(t *testing.T, entries map[string]string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "-proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for id, cwd := range entries {
		cwdJSON, _ := json.Marshal(cwd)
		line := `{"type":"user","cwd":` + string(cwdJSON) + `,"gitBranch":"main","message":{"content":"hello ` + id + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestPastSessions(t *testing.T) {
	work := t.TempDir()
	const id = "4f1c2a9e-0000-4000-8000-000000000001"
	root := craftHistory(t, map[string]string{id: work, "9b000000-other": work})
	m := agent.NewManager(agent.Options{Command: "/bin/sh", ProjectsDir: root})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "k").Handler())
	defer srv.Close()
	ctx := context.Background()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "k"})

	past, err := c.ListFilter(ctx, api.FilterPast)
	if err != nil {
		t.Fatal(err)
	}
	if len(past) != 2 {
		t.Fatalf("past = %+v", past)
	}
	for _, e := range past {
		if e.Status != api.StatusPast || e.Origin != api.OriginHistory || e.Dir != work || e.DirMissing ||
			e.Branch != "main" || e.Title != "hello "+e.ID || e.ClaudeSessionID != e.ID {
			t.Fatalf("entry = %+v", e)
		}
	}
	if live, err := c.List(ctx); err != nil || len(live) != 0 {
		t.Fatalf("default filter = %+v, %v", live, err)
	}

	s, err := c.Create(ctx, api.CreateRequest{Resume: id[:8], Name: "picked"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s.Args, []string{"--resume", id}) || s.Dir != work || s.Origin != api.OriginManaged || s.Name != "picked" {
		t.Fatalf("resumed = %+v", s)
	}
	// The resumed session carries its conversation before any hook, so the
	// conversation leaves the past list at once.
	all, err := c.ListFilter(ctx, api.FilterAll)
	if err != nil || len(all) != 2 || all[0].ID != s.ID || all[0].ClaudeSessionID != id ||
		all[1].Status != api.StatusPast || all[1].ID == id {
		t.Fatalf("all = %+v, %v", all, err)
	}

	// Extra args follow --resume <id>; the name defaults to the folder's.
	s2, err := c.Create(ctx, api.CreateRequest{Resume: "9b", Args: []string{"--model", "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s2.Args, []string{"--resume", "9b000000-other", "--model", "x"}) || s2.Name != filepath.Base(work) {
		t.Fatalf("resumed with args = %+v", s2)
	}

	req, _ := http.NewRequest("GET", srv.URL+"/v1/sessions?filter=bogus", nil)
	req.Header.Set("Authorization", "Bearer k")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad filter: %v %v", resp, err)
	}
}

func TestResumeErrors(t *testing.T) {
	work := t.TempDir()
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	const liveID = "11111111-live"
	root := craftHistory(t, map[string]string{
		"dead0001-a": work, "dead0002-b": work,
		"70ne0000-x": gone,
		liveID:       work,
	})
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	m := agent.NewManager(agent.Options{Command: "/bin/sh", ProjectsDir: root})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "k").Handler())
	defer srv.Close()
	ctx := context.Background()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "k"})

	code := func(err error) int {
		var he *hub.HTTPError
		if !errors.As(err, &he) {
			t.Fatalf("err = %v, want an HTTPError", err)
		}
		return he.Code
	}
	resume := func(id string) error {
		_, err := c.Create(ctx, api.CreateRequest{Resume: id})
		return err
	}
	if err := resume("nope"); code(err) != 404 {
		t.Fatalf("unknown: %v", err)
	}
	if err := resume("dead"); code(err) != 409 {
		t.Fatalf("ambiguous: %v", err)
	}
	if err := resume("70ne"); code(err) != 400 || !strings.Contains(err.Error(), "no longer exists") {
		t.Fatalf("dir gone: %v", err)
	}
	if _, err := c.Create(ctx, api.CreateRequest{Resume: liveID, Dir: work}); code(err) != 400 {
		t.Fatalf("resume with dir: %v", err)
	}

	// A hook makes a held session run liveID: it leaves the past list and resume refuses.
	sess, err := c.Create(ctx, api.CreateRequest{Dir: work, Name: "held"})
	if err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(root, "-proj", liveID+".jsonl")
	if err := c.Hook(ctx, api.HookEvent{Event: "Stop", SessionID: liveID, TranscriptPath: transcript, ClawshSessionID: sess.ID}); err != nil {
		t.Fatal(err)
	}
	if err := resume(liveID); code(err) != 409 || !strings.Contains(err.Error(), "attach it instead") {
		t.Fatalf("live: %v", err)
	}
	past, err := c.ListFilter(ctx, api.FilterPast)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range past {
		if e.ID == liveID {
			t.Fatalf("live conversation listed as past: %+v", e)
		}
	}
}

// Resuming one conversation twice, before claude's first hook links the
// session to it, must not start it twice, also when both resumes race.
func TestResumeTwiceWithoutHook(t *testing.T) {
	work := t.TempDir()
	const id = "5e000000-0000-4000-8000-000000000002"
	root := craftHistory(t, map[string]string{id: work})
	// A stand-in for claude that ignores --resume and keeps running.
	fake := filepath.Join(t.TempDir(), "fake-claude")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := agent.NewManager(agent.Options{Command: fake, ProjectsDir: root})
	defer m.Shutdown()
	srv := httptest.NewServer(agent.NewServer(m, "k").Handler())
	defer srv.Close()
	ctx := context.Background()
	c := hub.NewClient(hub.Host{Name: "t", URL: srv.URL, Token: "k"})

	const n = 8
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := c.Create(ctx, api.CreateRequest{Resume: id})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	started := 0
	for err := range errs {
		if err == nil {
			started++
			continue
		}
		var he *hub.HTTPError
		if !errors.As(err, &he) || he.Code != http.StatusConflict {
			t.Fatalf("err = %v, want 409", err)
		}
	}
	if started != 1 {
		t.Fatalf("%d resumes started, want 1", started)
	}

	// Sequential: the first resume is registered, still with no hook.
	_, err := c.Create(ctx, api.CreateRequest{Resume: id})
	var he *hub.HTTPError
	if !errors.As(err, &he) || he.Code != http.StatusConflict || !strings.Contains(err.Error(), "attach it instead") {
		t.Fatalf("second resume: %v", err)
	}
	if past, err := c.ListFilter(ctx, api.FilterPast); err != nil || len(past) != 0 {
		t.Fatalf("past = %+v, %v", past, err)
	}
}
