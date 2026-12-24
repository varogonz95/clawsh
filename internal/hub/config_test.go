package hub

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeURL(t *testing.T) {
	cases := []struct{ in, port, want string }{
		{"192.168.1.20", "7420", "http://192.168.1.20:7420"},
		{" 192.168.1.20 ", "", "http://192.168.1.20:7420"},
		{"192.168.1.20", "7500", "http://192.168.1.20:7500"},
		{"desk:7600", "7500", "http://desk:7600"},
		{"fe80::1", "7420", "http://[fe80::1]:7420"},
		{"[fe80::1]", "7420", "http://[fe80::1]:7420"},
		{"[fe80::1]:9000", "7420", "http://[fe80::1]:9000"},
		{"http://desk:7420/", "7500", "http://desk:7420"},
		{"https://desk.example", "7420", "https://desk.example"},
	}
	for _, c := range cases {
		got, err := NormalizeURL(c.in, c.port)
		if err != nil || got != c.want {
			t.Errorf("NormalizeURL(%q, %q) = %q, %v; want %q", c.in, c.port, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "  ", "ftp://desk", "http://", "desk/x", "u@desk", "desk:", "[::1]:", ":7420", "[]", "a:b:c", "desk:port"} {
		if got, err := NormalizeURL(bad, "7420"); err == nil {
			t.Errorf("NormalizeURL(%q) = %q, want an error", bad, got)
		}
	}
}

func TestAddHost(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "hosts.toml")
	if err := AddHost(path, Host{Name: "desk", URL: "http://desk:7420", Token: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := AddHost(path, Host{Name: "lap", URL: "http://lap:7420", Token: "b"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil || len(cfg.Hosts) != 2 || cfg.Hosts[1].Name != "lap" || cfg.Hosts[1].Token != "b" {
		t.Fatalf("config: %+v %v", cfg, err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v %v", st, err)
	}
	if err := AddHost(path, Host{Name: "desk", URL: "http://x:1", Token: "c"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("duplicate: %v", err)
	}
	if err := AddHost(path, Host{Name: "x", URL: "desk"}); err == nil {
		t.Fatal("a URL without a scheme should be refused")
	}

	broken := filepath.Join(t.TempDir(), "hosts.toml")
	if err := os.WriteFile(broken, []byte("[[host]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AddHost(broken, Host{Name: "a", URL: "http://a:1", Token: "t"}); err == nil {
		t.Fatal("a broken file should not be overwritten")
	}
	if b, _ := os.ReadFile(broken); string(b) != "[[host]\n" {
		t.Fatalf("broken file changed: %q", b)
	}
}
