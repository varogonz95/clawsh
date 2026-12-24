// clawsh — manage Claude Code sessions across machines.
//
//	clawsh agent                     run on every machine that hosts sessions
//	clawsh token                     print this machine's agent token
//	clawsh mcp                       MCP stub for the Claude Code plugin (see plugin/)
//	clawsh hosts                     check which configured agents are reachable
//	clawsh hosts add <name> <addr>   add an agent to hosts.toml
//	clawsh ls [host]                 list sessions on all (or one) hosts
//	clawsh new <host> [flags] [-- claude args...]
//	clawsh run [-- claude args...]   start a session on the local agent and attach
//	clawsh attach <host>/<id>        attach; Ctrl-] detaches
//	clawsh kill <host>/<id>
//	clawsh web                       browser UI for every host and session
//	clawsh update                    self-update from the latest GitHub release
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/varogonz95/clawsh/internal/agent"
	"github.com/varogonz95/clawsh/internal/api"
	"github.com/varogonz95/clawsh/internal/hub"
	"github.com/varogonz95/clawsh/internal/mcp"
	"github.com/varogonz95/clawsh/internal/paths"
	"github.com/varogonz95/clawsh/internal/update"
	"github.com/varogonz95/clawsh/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	if exe, err := os.Executable(); err == nil {
		update.CleanupOld(exe)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "agent":
		err = runAgent(args)
	case "token":
		err = runToken(args)
	case "mcp":
		err = runMCP(args)
	case "hook":
		runHook(args) // never fails: it runs inside Claude Code's hooks
	case "hosts":
		err = runHosts(args)
	case "ls", "list":
		err = runList(args)
	case "new":
		err = runNew(args)
	case "run":
		err = runRun(args)
	case "resume":
		err = runResume(args)
	case "attach", "a":
		err = runAttach(args)
	case "kill", "rm":
		err = runKill(args)
	case "web":
		err = runWeb(args)
	case "update":
		err = runUpdate(args)
	case "version":
		fmt.Println("clawsh", api.Version)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
	var ee exitError
	if errors.As(err, &ee) {
		os.Exit(ee.code)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "clawsh:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage: clawsh <command> [args]

agent side (run on each machine):
  agent [--listen :7420] [--claude claude] [--token-file path] [--scrollback bytes]
        [--env-file path] [--detach] [--web] [--web-listen 127.0.0.1:7421] [--no-open]
                                     --web also serves the browser UI from this process
  agent install-service [--uninstall] [--dry-run] [--listen :7420] [--claude claude]
                                     run the agent at login as a per-user service
  token [--token-file path]
  mcp [--listen :7420] [--claude claude] [--token-file path] [--log-file path]
      [--no-spawn] [--no-announce]
                                     MCP stdio stub run by the Claude Code plugin:
                                     starts an agent if none runs, announces the session

  hook <Event> [--listen :7420] [--token-file path]
                                     Claude Code hook command: reports the event to the local agent
                                     (stdin = hook JSON; always exits 0, prints nothing)

hub side (run anywhere; reads hosts.toml):
  hosts                              reachability of every configured agent
  hosts add <name> <address> [--port 7420] [--token key] [--no-test]
                                     add an agent; address is an IP or host name
                                     (http:// is implied); key read from stdin if omitted
  ls [host] [--past]                 list sessions; --past adds ended conversations
  new <host> [--dir d] [--name n] [--detached] [-- claude args...]
  run [--name n] [-- claude args...] start a session on the local agent, here (no hosts.toml)
  resume <host>/<id> [--name n] [--detached]
                                     continue an ended conversation (id from ls --past)
  attach <host>/<id>                 attach (id prefix ok); Ctrl-] detaches
  kill <host>/<id>                   stop and remove a session
  web [--listen 127.0.0.1:7421] [--no-open]
                                     open the browser UI (loopback only)

update [--check] [--version X] [--force]
                                     replace this binary with the latest release

hub commands accept --config (default: `+hub.DefaultConfigPath()+`)
`)
}

// ---------- agent side ----------

func runAgent(args []string) error {
	if len(args) > 0 && args[0] == "install-service" {
		return runInstallService(args[1:])
	}
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	listen := fs.String("listen", ":7420", "address to listen on")
	claude := fs.String("claude", "claude", "claude executable (name on PATH or full path)")
	tokenFile := fs.String("token-file", agent.DefaultTokenPath(), "bearer token file (created on first run)")
	scrollback := fs.Int("scrollback", 2<<20, "bytes of output kept per session for replay")
	envFile := fs.String("env-file", paths.DefaultEnvFile(), "KEY=VALUE file applied to the agent's environment (sessions inherit it)")
	detach := fs.Bool("detach", false, "re-run detached from this terminal and exit")
	withWeb := fs.Bool("web", false, "also serve the web UI (like clawsh web) from this process")
	webListen := fs.String("web-listen", "127.0.0.1:7421", "loopback address for the web UI (with --web)")
	noOpen := fs.Bool("no-open", false, "with --web: print the web UI link without opening a browser")
	_ = fs.Parse(args)

	if *detach {
		return detachAgent(fs)
	}
	// A missing file is an error only for a path the user chose. The service
	// passes the default path explicitly; if that file is deleted, the agent
	// must still start rather than crash-loop under systemd or launchd.
	required := false
	fs.Visit(func(f *flag.Flag) { required = required || f.Name == "env-file" })
	required = required && filepath.Clean(*envFile) != filepath.Clean(paths.DefaultEnvFile())
	if err := agent.ApplyEnvFile(*envFile, required); err != nil {
		return fmt.Errorf("env-file: %w", err)
	}

	token, created, err := agent.LoadOrCreateToken(*tokenFile)
	if err != nil {
		return fmt.Errorf("token: %w", err)
	}
	if created {
		log.Printf("generated new token in %s", *tokenFile)
		log.Printf("add it to hosts.toml on your hub machine:  token = %q", token)
	}
	cfgPath := hub.DefaultConfigPath()
	if made, err := hub.EnsureLocalHost(cfgPath, *listen, token); err != nil {
		log.Printf("could not create %s with a local host: %v", cfgPath, err)
	} else if made {
		log.Printf("created %s with host %q for this agent", cfgPath, "local")
	}

	// Both listeners open before anything runs, so a port in use fails fast.
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	var serveWeb func(context.Context) error
	if *withWeb {
		if serveWeb, err = startWeb(webOptions{
			configPath: cfgPath, listen: *webListen, noOpen: *noOpen,
			theme: web.DefaultTheme, appearance: web.DefaultAppearance,
		}); err != nil {
			ln.Close()
			return fmt.Errorf("web: %w", err)
		}
	}

	m := agent.NewManager(agent.Options{Command: *claude, Scrollback: *scrollback, HistoryFile: agent.DefaultHistoryPath()})
	srv := &http.Server{
		Handler:           agent.NewServer(m, token).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	webDone := make(chan struct{})
	if serveWeb != nil {
		go func() {
			defer close(webDone)
			if err := serveWeb(ctx); err != nil {
				log.Printf("web UI stopped: %v", err)
			}
		}()
	} else {
		close(webDone)
	}
	go func() {
		<-ctx.Done()
		log.Print("shutting down: stopping sessions")
		m.Shutdown()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	log.Printf("clawsh agent %s listening on %s (claude: %s)", api.Version, *listen, *claude)
	err = srv.Serve(ln)
	stop() // the agent ended on its own: stop the web UI too
	<-webDone
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runToken(args []string) error {
	fs := flag.NewFlagSet("token", flag.ExitOnError)
	tokenFile := fs.String("token-file", agent.DefaultTokenPath(), "bearer token file")
	_ = fs.Parse(args)
	token, _, err := agent.LoadOrCreateToken(*tokenFile)
	if err != nil {
		return err
	}
	fmt.Println(token)
	return nil
}

// runMCP is started by Claude Code (via the plugin's .mcp.json) for every
// session. stdout belongs to the MCP protocol; logs go to stderr, which Claude
// Code keeps in its MCP logs. It exits on stdin EOF or SIGINT/SIGTERM.
func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	listen := fs.String("listen", ":7420", "agent address (and --listen for a spawned agent)")
	claude := fs.String("claude", "claude", "--claude for a spawned agent")
	tokenFile := fs.String("token-file", agent.DefaultTokenPath(), "agent token file")
	logFile := fs.String("log-file", mcp.DefaultLogPath(), "spawned agent's log")
	noSpawn := fs.Bool("no-spawn", false, "don't start an agent when none answers")
	noAnnounce := fs.Bool("no-announce", false, "don't list this session on the agent")
	_ = fs.Parse(args)
	log.SetOutput(os.Stderr)
	log.SetPrefix("clawsh mcp: ")

	dir := os.Getenv("CLAUDE_PROJECT_DIR")
	if dir == "" {
		dir, _ = os.Getwd()
	}
	// A claude launched by clawsh already belongs to the agent that launched it.
	managed := os.Getenv("CLAWSH_SESSION_ID") != ""

	// Claude Code stops MCP servers with SIGINT rather than closing stdin.
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- mcp.Serve(os.Stdin, os.Stdout) }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		mcp.Run(ctx, mcp.Options{
			Listen: *listen, Claude: *claude, TokenFile: *tokenFile, LogFile: *logFile,
			Spawn: !*noSpawn, Announce: !*noAnnounce && !managed,
			Dir: dir, Pid: os.Getppid(),
		})
	}()
	var err error
	select {
	case err = <-served: // stdin closed
	case <-ctx.Done():
	}
	cancel()
	select { // let Run withdraw the announcement
	case <-done:
	case <-time.After(3 * time.Second):
	}
	return err
}

// ---------- hub side ----------

func hubFlags(name string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	cfg := fs.String("config", hub.DefaultConfigPath(), "hosts config file")
	return fs, cfg
}

// parseInterspersed lets flags appear before or after positional args.
// Everything after a literal "--" is returned as passthrough.
func parseInterspersed(fs *flag.FlagSet, args []string) (pos, passthrough []string) {
	for {
		_ = fs.Parse(args)
		rest := fs.Args()
		consumed := len(args) - len(rest)
		if consumed > 0 && args[consumed-1] == "--" {
			return pos, rest
		}
		if len(rest) == 0 {
			return pos, nil
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

func splitTarget(t string) (host, id string, err error) {
	host, id, ok := strings.Cut(t, "/")
	if !ok || host == "" || id == "" {
		return "", "", fmt.Errorf("target must be <host>/<id>, got %q", t)
	}
	return host, id, nil
}

func runHosts(args []string) error {
	if len(args) > 0 && args[0] == "add" {
		return runHostsAdd(args[1:])
	}
	fs, cfgPath := hubFlags("hosts")
	parseInterspersed(fs, args)
	ensureDefaultLocalConfig(*cfgPath)
	cfg, err := hub.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "HOST\tURL\tSTATUS")
	for _, o := range hub.Overview(context.Background(), cfg.Hosts) {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", o.Name, o.URL, hostStatus(o))
	}
	return tw.Flush()
}

func hostStatus(o api.HostOverview) string {
	switch {
	case o.Online:
		return fmt.Sprintf("ok (%s, %s, %s)", o.Health.Host, o.Health.OS, api.DisplayVersion(o.Health.Version))
	case o.Health == nil:
		return "unreachable: " + o.Error
	default:
		return "auth failed: " + o.Error
	}
}

// runHostsAdd adds an agent to hosts.toml. The access key is best read from
// stdin: a --token flag ends up in shell history and the process list.
func runHostsAdd(args []string) error {
	fs, cfgPath := hubFlags("hosts add")
	port := fs.String("port", hub.DefaultPort, "agent port, when the address names none")
	token := fs.String("token", "", "access key (clawsh token on that machine); read from stdin when omitted")
	noTest := fs.Bool("no-test", false, "don't check the connection after adding")
	pos, _ := parseInterspersed(fs, args)
	if len(pos) != 2 {
		return errors.New("usage: clawsh hosts add <name> <address> [--port 7420] [--token key] [--no-test]")
	}
	u, err := hub.NormalizeURL(pos[1], *port)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(*token)
	if key == "" {
		if key, err = readAccessKey(); err != nil {
			return err
		}
	}
	h := hub.Host{Name: strings.TrimSpace(pos[0]), URL: u, Token: key}
	if err := hub.AddHost(*cfgPath, h); err != nil {
		return err
	}
	fmt.Printf("added %s (%s) to %s\n", h.Name, h.URL, *cfgPath)
	if *noTest {
		return nil
	}
	o := hub.Overview(context.Background(), []hub.Host{h})[0]
	if o.Online {
		fmt.Println(hostStatus(o))
	} else {
		fmt.Fprintf(os.Stderr, "warning: %s (saved anyway; fix with clawsh web or by editing the file)\n", hostStatus(o))
	}
	return nil
}

// readAccessKey reads the key from the terminal without echo, or the first
// line of stdin when it is not a terminal.
func readAccessKey() (string, error) {
	fd := int(os.Stdin.Fd())
	var key string
	if term.IsTerminal(fd) {
		fmt.Fprint(os.Stderr, "Access key (run clawsh token on that machine): ")
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		key = string(b)
	} else {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", errors.New("no access key: pass --token or pipe it on stdin")
		}
		key = line
	}
	if key = strings.TrimSpace(key); key == "" {
		return "", errors.New("access key is required")
	}
	return key, nil
}

func runList(args []string) error {
	fs, cfgPath := hubFlags("ls")
	past := fs.Bool("past", false, "also list ended conversations that can be resumed")
	pos, _ := parseInterspersed(fs, args)
	ensureDefaultLocalConfig(*cfgPath)
	cfg, err := hub.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	hosts := cfg.Hosts
	if len(pos) > 0 {
		h, err := cfg.Find(pos[0])
		if err != nil {
			return err
		}
		hosts = []hub.Host{h}
	}

	ov := hub.Overview(context.Background(), hosts)
	type row struct {
		api.HostOverview
		external []api.External
		past     []api.Session
	}
	results := make([]row, len(ov))
	var wg sync.WaitGroup
	for i := range ov {
		results[i].HostOverview = ov[i]
		if !ov[i].Online {
			continue
		}
		wg.Add(1)
		go func(i int, h hub.Host) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), hub.OverviewTimeout)
			defer cancel()
			// Older agents lack /v1/external; treat any error as none.
			c := hub.NewClient(h)
			results[i].external, _ = c.Externals(ctx)
			if *past {
				// Older agents ignore the filter: pastOnly drops their live rows.
				all, _ := c.ListFilter(ctx, api.FilterPast)
				results[i].past = pastOnly(all)
			}
		}(i, hosts[i])
	}
	wg.Wait()
	sort.SliceStable(results, func(i, j int) bool { return results[i].Name < results[j].Name })

	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TARGET\tNAME\tSTATUS\tVIEWERS\tAGE\tDIR")
	var failed []row
	for _, r := range results {
		if !r.Online {
			failed = append(failed, r)
			continue
		}
		for _, s := range r.Sessions {
			status := string(s.Status)
			if s.ExitCode != nil {
				status = fmt.Sprintf("exited(%d)", *s.ExitCode)
			}
			fmt.Fprintf(tw, "%s/%s\t%s\t%s\t%d\t%s\t%s\n",
				r.Name, s.ID, s.Name, status, s.Viewers, age(s.Created), s.Dir)
		}
		for _, x := range r.external {
			fmt.Fprintf(tw, "%s/%s\t%s\texternal\t-\t%s\t%s\n",
				r.Name, x.ID, x.Name, age(x.Created), x.Dir)
		}
		for _, e := range r.past {
			name := e.Title
			if name == "" {
				name = e.Name
			}
			fmt.Fprintf(tw, "%s/%s\t%s\tpast\t-\t%s\t%s\n",
				r.Name, e.ID, name, age(e.Created), e.Dir)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, r := range failed {
		if r.Health != nil { // it answered but failed otherwise, e.g. a rejected access key
			fmt.Fprintf(os.Stderr, "! %s: %s\n", r.Name, r.Error)
		} else {
			fmt.Fprintf(os.Stderr, "! %s unreachable: %s\n", r.Name, r.Error)
		}
	}
	return nil
}

func runNew(args []string) error {
	fs, cfgPath := hubFlags("new")
	dir := fs.String("dir", "", "working directory on the remote machine (default: remote home)")
	name := fs.String("name", "", "session name (default: dir basename)")
	detached := fs.Bool("detached", false, "don't attach after creating")
	workspace := fs.Bool("workspace", false, "mark the folder as a clawsh workspace (writes .clawsh once)")
	pos, claudeArgs := parseInterspersed(fs, args)
	ensureDefaultLocalConfig(*cfgPath)
	if len(pos) != 1 {
		return errors.New("usage: clawsh new <host> [--dir d] [--name n] [--workspace] [--detached] [-- claude args...]")
	}
	cfg, err := hub.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	h, err := cfg.Find(pos[0])
	if err != nil {
		return err
	}
	req := api.CreateRequest{Name: *name, Dir: *dir, Args: claudeArgs, Workspace: *workspace}
	if cols, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		req.Cols, req.Rows = cols, rows
	}
	c := hub.NewClient(h)
	s, err := c.Create(context.Background(), req)
	if err != nil {
		return err
	}
	fmt.Printf("created %s/%s in %s\n", h.Name, s.ID, s.Dir)
	if *detached {
		return nil
	}
	return hub.Attach(context.Background(), c, s.ID)
}

func runResume(args []string) error {
	fs, cfgPath := hubFlags("resume")
	name := fs.String("name", "", "session name (default: the conversation's clawsh name, else the folder's)")
	detached := fs.Bool("detached", false, "don't attach after resuming")
	pos, _ := parseInterspersed(fs, args)
	ensureDefaultLocalConfig(*cfgPath)
	if len(pos) != 1 {
		return errors.New("usage: clawsh resume <host>/<id> [--name n] [--detached]")
	}
	hostName, id, err := splitTarget(pos[0])
	if err != nil {
		return err
	}
	cfg, err := hub.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	h, err := cfg.Find(hostName)
	if err != nil {
		return err
	}
	c := hub.NewClient(h)
	// Resolve the id against the agent's past sessions first: an agent too
	// old to know CreateRequest.Resume would ignore it and start a fresh
	// claude in its home folder.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	past, err := c.ListFilter(ctx, api.FilterPast)
	cancel()
	if err != nil {
		return err
	}
	full, err := matchPast(pastOnly(past), id)
	if err != nil {
		return fmt.Errorf("%s/%s: %w", h.Name, id, err)
	}
	req := api.CreateRequest{Name: *name, Resume: full}
	if cols, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		req.Cols, req.Rows = cols, rows
	}
	s, err := c.Create(context.Background(), req)
	if err != nil {
		return err
	}
	fmt.Printf("resumed %s/%s in %s\n", h.Name, s.ID, s.Dir)
	if *detached {
		return nil
	}
	return hub.Attach(context.Background(), c, s.ID)
}

// pastOnly keeps the StatusPast entries of a ?filter=past answer.
func pastOnly(list []api.Session) []api.Session {
	var out []api.Session
	for _, s := range list {
		if s.Status == api.StatusPast {
			out = append(out, s)
		}
	}
	return out
}

// matchPast resolves a full id or unique prefix among past sessions.
func matchPast(past []api.Session, id string) (string, error) {
	var match string
	for _, s := range past {
		if s.ID == id {
			return id, nil
		}
		if strings.HasPrefix(s.ID, id) {
			if match != "" {
				return "", errors.New("id prefix matches more than one past session")
			}
			match = s.ID
		}
	}
	if match == "" {
		return "", errors.New("no past session with that id (see clawsh ls --past)")
	}
	return match, nil
}

func runAttach(args []string) error {
	fs, cfgPath := hubFlags("attach")
	pos, _ := parseInterspersed(fs, args)
	ensureDefaultLocalConfig(*cfgPath)
	if len(pos) != 1 {
		return errors.New("usage: clawsh attach <host>/<id>")
	}
	hostName, id, err := splitTarget(pos[0])
	if err != nil {
		return err
	}
	cfg, err := hub.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	h, err := cfg.Find(hostName)
	if err != nil {
		return err
	}
	return hub.Attach(context.Background(), hub.NewClient(h), id)
}

func runKill(args []string) error {
	fs, cfgPath := hubFlags("kill")
	pos, _ := parseInterspersed(fs, args)
	ensureDefaultLocalConfig(*cfgPath)
	if len(pos) != 1 {
		return errors.New("usage: clawsh kill <host>/<id>")
	}
	hostName, id, err := splitTarget(pos[0])
	if err != nil {
		return err
	}
	cfg, err := hub.LoadConfig(*cfgPath)
	if err != nil {
		return err
	}
	h, err := cfg.Find(hostName)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hub.NewClient(h).Kill(ctx, id); err != nil {
		return err
	}
	fmt.Printf("killed %s/%s\n", hostName, id)
	return nil
}

func runWeb(args []string) error {
	fs, cfgPath := hubFlags("web")
	listen := fs.String("listen", "127.0.0.1:7421", "loopback address for the web UI")
	noOpen := fs.Bool("no-open", false, "print the URL without opening a browser")
	theme := fs.String("theme", web.DefaultTheme, "web UI theme: clawsh, vscode or ayu")
	appearance := fs.String("appearance", web.DefaultAppearance, "web UI appearance: dark, light or system")
	parseInterspersed(fs, args)
	ensureDefaultLocalConfig(*cfgPath)
	serve, err := startWeb(webOptions{
		configPath: *cfgPath, listen: *listen, noOpen: *noOpen,
		theme: *theme, appearance: *appearance,
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx)
}

type webOptions struct {
	configPath, listen, theme, appearance string
	noOpen                                bool
}

// startWeb opens the web UI's listener, prints its link and opens a browser.
// The returned serve runs the UI until ctx ends.
func startWeb(o webOptions) (serve func(context.Context) error, err error) {
	// web.New checks again; failing here is before the listener is opened.
	if _, _, err := web.ResolveLook(o.theme, o.appearance); err != nil {
		return nil, err
	}
	if err := web.CheckLoopback(o.listen); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", o.listen)
	if err != nil {
		return nil, err
	}
	secret := web.NewSecret()
	srv, err := web.New(web.Options{
		ConfigPath: o.configPath,
		Secret:     secret,
		Port:       ln.Addr().(*net.TCPAddr).Port,
		Theme:      o.theme,
		Appearance: o.appearance,
	})
	if err != nil {
		ln.Close()
		return nil, err
	}
	httpSrv := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}

	u := fmt.Sprintf("http://%s/?k=%s", ln.Addr(), secret)
	fmt.Printf("clawsh web: open %s\n(Ctrl-C to stop)\n", u)
	var rd *web.Redirect
	if !o.noOpen {
		// The browser gets a private file that redirects to u, never u itself:
		// a command line is visible to every local user.
		if rd, err = web.WriteRedirect(u); err != nil {
			fmt.Fprintf(os.Stderr, "clawsh web: couldn't prepare the browser launch (%v); open the link above\n", err)
			rd = nil
		} else {
			time.AfterFunc(30*time.Second, func() { _ = rd.Remove() })
			if err := web.OpenBrowser(rd.URL()); err != nil {
				fmt.Fprintf(os.Stderr, "clawsh web: couldn't open a browser (%v); open the link above\n", err)
			}
		}
	}
	return func(ctx context.Context) error {
		if rd != nil {
			defer rd.Remove()
		}
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if httpSrv.Shutdown(sctx) != nil {
				_ = httpSrv.Close() // open event streams don't end on their own
			}
		}()
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}, nil
}

func age(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	switch {
	case d < time.Minute:
		return d.String()
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// exitError makes main exit with a specific code without printing anything.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func runRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	name := fs.String("name", "", "session name (default: dir basename)")
	listen := fs.String("listen", ":7420", "local agent address")
	tokenFile := fs.String("token-file", agent.DefaultTokenPath(), "agent token file")
	pos, claudeArgs := parseInterspersed(fs, args)
	if len(pos) != 0 {
		return errors.New("usage: clawsh run [--name n] [--listen addr] [--token-file p] [-- claude args...]")
	}
	// Checked before the session exists, so a piped run leaves none behind.
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return errors.New("clawsh run needs an interactive terminal; use clawsh new <host> --detached from scripts")
	}
	return runLocal(context.Background(), *listen, *tokenFile, *name, claudeArgs, hub.AttachExit)
}

// runLocal creates a session on the local agent in the current directory and
// attaches to it. It returns exitError with claude's code when the session
// exits, nil on detach.
func runLocal(ctx context.Context, listen, tokenFile, name string, claudeArgs []string,
	attach func(context.Context, *hub.Client, string) (*int, error)) error {
	u, err := mcp.LocalURL(listen)
	if err != nil {
		return err
	}
	noAgent := fmt.Errorf("no local agent at %s; start one with 'clawsh agent' or 'clawsh agent install-service'", u)
	// Read only: without a token file there is no agent, and run must not
	// create one as a side effect.
	b, err := os.ReadFile(tokenFile)
	if errors.Is(err, fs.ErrNotExist) {
		return noAgent
	} else if err != nil {
		return err
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return noAgent
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	c := hub.NewClient(hub.Host{Name: "local", URL: u, Token: token})
	hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	_, err = c.Health(hctx)
	cancel()
	if err != nil {
		var he *hub.HTTPError
		if errors.As(err, &he) {
			return err // an agent answered but refused, e.g. a wrong token
		}
		return noAgent
	}
	req := api.CreateRequest{Name: name, Dir: cwd, Args: claudeArgs}
	if cols, rows, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
		req.Cols, req.Rows = cols, rows
	}
	s, err := c.Create(ctx, req)
	if err != nil {
		return err
	}
	code, err := attach(ctx, c, s.ID)
	if errors.Is(err, hub.ErrNotAttached) {
		// Nobody ever watched the session it just started: don't leave it running.
		kctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if kerr := c.Kill(kctx, s.ID); kerr != nil {
			return fmt.Errorf("%w (session local/%s left running: %v)", err, s.ID, kerr)
		}
		return err
	}
	if err != nil {
		// Attached, then lost (hangup, dropped connection): the session lives on.
		return fmt.Errorf("%w; session local/%s is still running, reattach with: clawsh attach local/%s", err, s.ID, s.ID)
	}
	if code != nil && *code != 0 {
		return exitError{*code}
	}
	return nil
}
