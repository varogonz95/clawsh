//go:build !windows

package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/varogonz95/clawsh/internal/agent"
	"github.com/varogonz95/clawsh/internal/api"
	"github.com/varogonz95/clawsh/internal/hub"
)

func del(t *testing.T, c *http.Client, url string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodDelete, url, nil)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func agentSessions(t *testing.T, url string) int {
	t.Helper()
	list, err := hub.NewClient(hub.Host{Name: "a", URL: url, Token: "tok"}).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

func TestCreateAndEndSession(t *testing.T) {
	agentURL := startAgent(t, "tok")
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", agentURL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	s := createViaWeb(t, c, base, "a")
	if agentSessions(t, agentURL) != 1 {
		t.Fatal("session not created on the agent")
	}
	if got := del(t, c, base+"/api/hosts/a/sessions/"+s.ID); got != http.StatusNoContent {
		t.Fatalf("delete: %d, want 204", got)
	}
	if agentSessions(t, agentURL) != 0 {
		t.Fatal("session not removed on the agent")
	}
}

func TestHostNameWithSpace(t *testing.T) {
	agentURL := startAgent(t, "tok")
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"my desk", agentURL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	s := createViaWeb(t, c, base, "my%20desk")
	if got := del(t, c, base+"/api/hosts/my%20desk/sessions/"+s.ID); got != http.StatusNoContent {
		t.Fatalf("delete: %d, want 204", got)
	}
}

func TestSessionErrors(t *testing.T) {
	agentURL := startAgent(t, "tok")
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", agentURL, "tok"}, testHost{"down", closedURL(t), "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)
	post := func(url string) int {
		resp, err := c.Post(url, "application/json", bytes.NewReader([]byte(`{}`)))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if got := post(base + "/api/hosts/nope/sessions"); got != http.StatusNotFound {
		t.Errorf("unknown host: %d, want 404", got)
	}
	if got := post(base + "/api/hosts/down/sessions"); got != http.StatusBadGateway {
		t.Errorf("offline host: %d, want 502", got)
	}
	if got := del(t, c, base+"/api/hosts/a/sessions/nope"); got != http.StatusNotFound {
		t.Errorf("unknown session: %d, want 404 relayed from the agent", got)
	}
}

func TestCreateRejectsForeignOrigin(t *testing.T) {
	agentURL := startAgent(t, "tok")
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", agentURL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	req, _ := http.NewRequest(http.MethodPost, base+"/api/hosts/a/sessions", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Origin", "http://evil.example")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", resp.StatusCode)
	}
	if agentSessions(t, agentURL) != 0 {
		t.Fatal("a cross-site request created a session")
	}
}

func TestAgentRejectingKeyIsBadGateway(t *testing.T) {
	agentURL := startAgent(t, "tok")
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"badkey", agentURL, "wrong"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	resp, err := c.Post(base+"/api/hosts/badkey/sessions", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var e api.Error
	json.NewDecoder(resp.Body).Decode(&e)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(e.Error, "access key rejected") {
		t.Fatalf("got %d %q, want 502 containing 'access key rejected'", resp.StatusCode, e.Error)
	}
}

func TestRecentDirsProxy(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh", HistoryFile: filepath.Join(t.TempDir(), "recent-dirs.json")})
	srv := httptest.NewServer(agent.NewServer(m, "tok").Handler())
	t.Cleanup(func() { srv.Close(); m.Shutdown() })
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", srv.URL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	get := func(url string) (int, string) {
		resp, err := c.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	if code, body := get(base + "/api/hosts/a/dirs/recent"); code != 200 || body != `{"dirs":[]}` {
		t.Fatalf("empty: %d %s", code, body)
	}
	dir := t.TempDir()
	body, _ := json.Marshal(api.CreateRequest{Dir: dir})
	resp, err := c.Post(base+"/api/hosts/a/sessions", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	code, got := get(base + "/api/hosts/a/dirs/recent")
	want, _ := json.Marshal(api.RecentDirs{Dirs: []string{dir}})
	if code != 200 || got != string(want) {
		t.Fatalf("got %d %s, want %s", code, got, want)
	}
	if code, _ := get(base + "/api/hosts/nope/dirs/recent"); code != http.StatusNotFound {
		t.Fatalf("unknown host: %d, want 404", code)
	}
}

func TestCreateForwardsWorkspace(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh", HistoryFile: filepath.Join(t.TempDir(), "recent-dirs.json")})
	srv := httptest.NewServer(agent.NewServer(m, "tok").Handler())
	t.Cleanup(func() { srv.Close(); m.Shutdown() })
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", srv.URL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	dir := t.TempDir()
	body, _ := json.Marshal(api.CreateRequest{Dir: dir, Workspace: true})
	resp, err := c.Post(base+"/api/hosts/a/sessions", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(dir, ".clawsh")); err != nil {
		t.Fatalf("workspace field not forwarded: %v", err)
	}
}

func TestListDirsProxy(t *testing.T) {
	m := agent.NewManager(agent.Options{Command: "/bin/sh", HistoryFile: filepath.Join(t.TempDir(), "recent-dirs.json")})
	srv := httptest.NewServer(agent.NewServer(m, "tok").Handler())
	t.Cleanup(func() { srv.Close(); m.Shutdown() })
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", srv.URL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "one"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	get := func(client *http.Client, host, path string) (int, string) {
		resp, err := client.Get(base + "/api/hosts/" + host + "/dirs/list?path=" + url.QueryEscape(path))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	code, got := get(c, "a", root)
	want, _ := json.Marshal(api.DirList{Path: root, Parent: filepath.Dir(root), Dirs: []string{"one"}})
	if code != 200 || got != string(want) {
		t.Fatalf("got %d %s, want %s", code, got, want)
	}
	if code, body := get(c, "a", filepath.Join(root, "f")); code != 400 || !strings.Contains(body, "not a directory") {
		t.Fatalf("file: %d %s, want 400 relayed", code, body)
	}
	if code, _ := get(c, "nope", root); code != http.StatusNotFound {
		t.Fatalf("unknown host: %d, want 404", code)
	}
	if code, _ := get(&http.Client{}, "a", root); code != http.StatusUnauthorized {
		t.Fatalf("no access key: %d, want 401", code)
	}
}

// craftProjects writes one Claude Code transcript recording cwd and returns the projects dir.
func craftProjects(t *testing.T, id, cwd string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "-proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cwdJSON, _ := json.Marshal(cwd)
	line := `{"type":"user","cwd":` + string(cwdJSON) + `,"message":{"content":"hi"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestPastSessionsProxy(t *testing.T) {
	const id = "abc12345-0000"
	agentURL := startAgentProjects(t, "tok", craftProjects(t, id, t.TempDir()))
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", agentURL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	resp, err := c.Get(base + "/api/hosts/a/sessions?filter=past")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	direct, err := hub.NewClient(hub.Host{Name: "a", URL: agentURL, Token: "tok"}).ListFilter(context.Background(), api.FilterPast)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(direct)
	if resp.StatusCode != 200 || strings.TrimSpace(string(b)) != string(want) || len(direct) != 1 || direct[0].Status != api.StatusPast {
		t.Fatalf("got %d %s, want %s", resp.StatusCode, b, want)
	}
	if code := status(t, c, base+"/api/hosts/a/sessions?filter=bogus"); code != http.StatusBadRequest {
		t.Fatalf("bad filter: %d, want the agent's 400", code)
	}
	if code := status(t, c, base+"/api/hosts/nope/sessions?filter=past"); code != http.StatusNotFound {
		t.Fatalf("unknown host: %d, want 404", code)
	}
	if code := status(t, http.DefaultClient, base+"/api/hosts/a/sessions"); code != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", code)
	}
}

func TestResumeThroughCreate(t *testing.T) {
	const id = "abc12345-0000"
	work := t.TempDir()
	agentURL := startAgentProjects(t, "tok", craftProjects(t, id, work))
	cfg := filepath.Join(t.TempDir(), "hosts.toml")
	writeHosts(t, cfg, testHost{"a", agentURL, "tok"})
	_, base := startServer(t, cfg)
	c := login(t, base)

	post := func(body string) (int, []byte) {
		resp, err := c.Post(base+"/api/hosts/a/sessions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}
	if code, b := post(`{"resume":"zzz"}`); code != http.StatusNotFound || !strings.Contains(string(b), "not found") {
		t.Fatalf("bad id: %d %s", code, b)
	}
	code, b := post(`{"resume":"abc","cols":100,"rows":30}`)
	var s api.Session
	_ = json.Unmarshal(b, &s)
	if code != http.StatusCreated || strings.Join(s.Args, " ") != "--resume "+id || s.Dir != work {
		t.Fatalf("resume: %d %s", code, b)
	}
	if agentSessions(t, agentURL) != 1 {
		t.Fatal("session not created on the agent")
	}
}
