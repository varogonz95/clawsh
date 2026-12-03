package hub

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/varogonz95/clawsh/internal/paths"
)

// DefaultPort is the agent's port when an address names none.
const DefaultPort = "7420"

type Host struct {
	Name  string `toml:"name"`
	URL   string `toml:"url"`   // e.g. http://192.168.1.20:7420
	Token string `toml:"token"` // from `clawsh token` on that machine
}

type Config struct {
	Hosts []Host `toml:"host"`
}

func DefaultConfigPath() string {
	return filepath.Join(paths.ConfigDir(), "hosts.toml")
}

func LoadConfig(path string) (*Config, error) {
	var c Config
	if _, err := toml.DecodeFile(path, &c); err != nil {
		return nil, fmt.Errorf("load %s: %w (see hosts.example.toml)", path, err)
	}
	seen := map[string]bool{}
	for i, h := range c.Hosts {
		if h.Name == "" || h.URL == "" {
			return nil, fmt.Errorf("%s: host #%d needs name and url", path, i+1)
		}
		if err := ValidateURL(h.URL); err != nil {
			return nil, fmt.Errorf("%s: host %q: %w", path, h.Name, err)
		}
		if seen[h.Name] {
			return nil, fmt.Errorf("%s: duplicate host name %q", path, h.Name)
		}
		seen[h.Name] = true
		c.Hosts[i].URL = strings.TrimRight(h.URL, "/")
	}
	return &c, nil
}

func (c *Config) Find(name string) (Host, error) {
	for _, h := range c.Hosts {
		if h.Name == name {
			return h, nil
		}
	}
	return Host{}, fmt.Errorf("unknown host %q", name)
}

// ValidateURL checks that a host URL is an http or https URL with a host.
// Its message never contains the URL, which may carry credentials.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("url must be http:// or https:// followed by a host")
	}
	return nil
}

// NormalizeURL turns an address into a host URL. A bare host or IP
// ("192.168.1.20", "desk:7500", "fe80::1") gets http:// and, without a port,
// port; a URL with a scheme is kept as is. A trailing slash is dropped. Like
// ValidateURL, its error never contains the address.
func NormalizeURL(raw, port string) (string, error) {
	s := strings.TrimSpace(raw)
	hasScheme := strings.Contains(s, "://")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "", errors.New("url is required")
	}
	if !hasScheme {
		bad := errors.New("address must be a host name or IP, optionally with :port")
		if strings.ContainsAny(s, "/?#@ ") {
			return "", bad
		}
		var host string
		if h, p, err := net.SplitHostPort(s); err == nil {
			if p == "" { // "desk:"
				return "", bad
			}
			host, port = h, p
		} else {
			host = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
			if strings.Contains(host, ":") && net.ParseIP(host) == nil {
				return "", bad // only a bare IPv6 address has colons and no port
			}
		}
		if host == "" { // ":7420"
			return "", bad
		}
		if port == "" {
			port = DefaultPort
		}
		s = "http://" + net.JoinHostPort(host, port)
	}
	if err := ValidateURL(s); err != nil {
		return "", err
	}
	return s, nil
}

// AddHost appends h to the config at path, creating the file if it doesn't
// exist. A file that doesn't parse, or a host with the same name, is an
// error; the file is then left untouched. Comments of a hand-edited file are
// not kept; the previous file is saved as hosts.toml.bak.
func AddHost(path string, h Host) error {
	if err := ValidateHost(h); err != nil {
		return err
	}
	var hosts []Host
	cfg, err := LoadConfig(path)
	switch {
	case err == nil:
		hosts = cfg.Hosts
	case errors.Is(err, fs.ErrNotExist):
	default:
		return err
	}
	for _, x := range hosts {
		if x.Name == h.Name {
			return fmt.Errorf("a host named %q already exists in %s", h.Name, path)
		}
	}
	data, err := EncodeConfig(append(hosts, h))
	if err != nil {
		return err
	}
	return WriteAtomic(path, data)
}

// ValidateHost checks the fields hosts.toml requires of every host.
func ValidateHost(h Host) error {
	if h.Name == "" {
		return errors.New("name is required")
	}
	if h.URL == "" {
		return errors.New("url is required")
	}
	return ValidateURL(h.URL)
}

// EncodeConfig renders hosts as hosts.toml content. Comments and formatting
// of a hand-edited file are not kept.
func EncodeConfig(hosts []Host) ([]byte, error) {
	var b bytes.Buffer
	if err := toml.NewEncoder(&b).Encode(Config{Hosts: hosts}); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// LocalHostURL is the URL a hub on the agent's own machine uses to reach an
// agent listening on listen: wildcard hosts become localhost.
func LocalHostURL(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		host, port = listen, DefaultPort
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// EnsureLocalHost creates the config at path with a single "local" host for
// the agent listening on listen, but only if the file doesn't exist. An
// existing file is never touched.
func EnsureLocalHost(path, listen, token string) (created bool, err error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	data, err := EncodeConfig([]Host{{Name: "local", URL: LocalHostURL(listen), Token: token}})
	if err != nil {
		return false, err
	}
	if err := WriteAtomic(path, data); err != nil {
		return false, err
	}
	return true, nil
}
