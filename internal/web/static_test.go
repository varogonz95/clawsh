//go:build !windows

package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/varogonz95/clawsh/internal/api"
)

// Every file referenced by index.html and app.css must be embedded and served.
func TestStaticAssetsServed(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	c := login(t, base)

	read := func(path string) string {
		resp, err := c.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %s", path, resp.Status)
		}
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}

	index := read("/")
	refs := regexp.MustCompile(`(?:src|href)="(/static/[^"]+)"`).FindAllStringSubmatch(index, -1)
	if len(refs) < 5 {
		t.Fatalf("index.html references only %d static files", len(refs))
	}
	for _, m := range refs {
		read(m[1])
	}
	css := read("/static/app.css")
	for _, m := range regexp.MustCompile(`url\('([^']+)'\)`).FindAllStringSubmatch(css, -1) {
		read("/static/" + m[1])
	}
}

// The page must not be framed by another site (clickjacking).
func TestIndexNotFramable(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != "frame-ancestors 'none'" {
		t.Errorf("Content-Security-Policy = %q, want frame-ancestors 'none'", got)
	}
}

func TestIndexVersioned(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	index := string(b)
	if !strings.Contains(index, `<meta name="clawsh-version" content="`+api.Version+`">`) {
		t.Errorf("no version meta tag in:\n%s", index)
	}
	refs := regexp.MustCompile(`(?:src|href)="(/static/[^"]+)"`).FindAllStringSubmatch(index, -1)
	if len(refs) < 5 {
		t.Fatalf("only %d static refs", len(refs))
	}
	for _, m := range refs {
		if !strings.HasSuffix(m[1], "?v="+url.QueryEscape(api.Version)) {
			t.Errorf("%s has no version query", m[1])
		}
	}
}

func TestStaticRevalidates(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	c := login(t, base)
	resp, err := c.Get(base + "/static/app.js?v=x")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	etag := resp.Header.Get("ETag")
	if resp.StatusCode != http.StatusOK || etag == "" || resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("status %s, ETag %q, Cache-Control %q", resp.Status, etag, resp.Header.Get("Cache-Control"))
	}
	req, _ := http.NewRequest(http.MethodGet, base+"/static/app.js", nil)
	req.Header.Set("If-None-Match", etag)
	resp, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("status = %s, want 304", resp.Status)
	}
}

func TestStaticMissingIs404(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	req, _ := http.NewRequest(http.MethodGet, base+"/static/nope.js", nil)
	req.Header.Set("If-None-Match", `"`+api.Version+`:/nope.js"`)
	resp, err := login(t, base).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound || resp.Header.Get("ETag") != "" {
		t.Errorf("status %s, ETag %q", resp.Status, resp.Header.Get("ETag"))
	}
}

func TestStaticETagFollowsContent(t *testing.T) {
	etag := func(content string) string {
		files := fstest.MapFS{"app.js": {Data: []byte(content)}}
		h := (&Server{}).cacheStatic(files, http.FileServerFS(files))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
		return rec.Header().Get("ETag")
	}
	a, b := etag("one"), etag("two")
	if a == "" || a == b {
		t.Errorf("ETags %q and %q: same version, different content must differ", a, b)
	}
	if a != etag("one") {
		t.Error("ETag not stable for the same content")
	}
}

// The duplicate-session route and its helpers must ship in app.js.
func TestAppHasDuplicate(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	resp, err := login(t, base).Get(base + "/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	for _, want := range []string{"'dup'", "nextName", "joinArgs", "splitArgs"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}

// The session view has a sessions panel; the script builds it and the stylesheet lays it out.
func TestStaticSessionsPanel(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	c := login(t, base)
	read := func(path string) string {
		resp, err := c.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if js := read("/static/app.js"); !strings.Contains(js, "sessions-panel") || !strings.Contains(js, "clawsh.sidebar") {
		t.Error("app.js does not build the sessions panel")
	}
	if css := read("/static/app.css"); !strings.Contains(css, ".sessions-panel") {
		t.Error("app.css does not style .sessions-panel")
	}
}

// The new-session dialog remembers the workspace checkbox under a fixed key
// and sends the field to the API.
func TestNewDialogWorkspaceCheckbox(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	c := login(t, base)
	resp, err := c.Get(base + "/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	js := string(b)
	for _, want := range []string{"'clawsh.workspaceMark'", "id: 'ns-workspace'", "workspace: data.get('workspace')", "Mark this folder as a workspace", "Creates a .clawsh file in the folder the first time."} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}

// The dialog's folder browser button is icon-only with an accessible name and
// talks to the dirs/list route.
func TestNewDialogFolderBrowser(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	c := login(t, base)
	resp, err := c.Get(base + "/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	js := string(b)
	for _, want := range []string{"'aria-label': 'Browse folders'", "title: 'Browse folders'", "/dirs/list?path=", "'Use this folder'", "'.. Up'"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}

// The dashboard's Past sessions section lists past sessions and resumes through session creation.
func TestAppHasPastSessions(t *testing.T) {
	_, base := startServer(t, noHosts(t))
	c := login(t, base)
	read := func(path string) string {
		resp, err := c.Get(base + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	js := read("/static/app.js")
	for _, want := range []string{"?filter=past`", "resume: e.id", "'Past sessions'", "'folder no longer exists'", "'aria-expanded'"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
	if css := read("/static/app.css"); !strings.Contains(css, ".past-head") {
		t.Error("app.css does not style .past-head")
	}
}
