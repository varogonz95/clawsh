# Commands

```
clawsh <command> [args]
```

Flags may appear before or after positional arguments. For `new`, everything after a literal `--` goes to claude.

## Agent side

Run these on each machine that hosts sessions.

### `clawsh agent`

Runs the agent in the foreground. Ctrl-C (or SIGTERM) stops every session and exits.

| Flag | Default | |
|---|---|---|
| `--listen` | `:7420` | Address to listen on |
| `--claude` | `claude` | Executable to run for every session (name on `PATH` or full path) |
| `--token-file` | `<config dir>/clawsh/agent.token` | Bearer token file, created on first run |
| `--scrollback` | `2097152` (2 MiB) | Bytes of output kept per session for replay |
| `--env-file` | `<config dir>/clawsh/agent.env` | `KEY=VALUE` lines (`#` comments and blank lines allowed; one pair of quotes around a value is stripped, otherwise values are taken as is) set in the agent's environment, which sessions inherit. A missing file is an error only if you pass the flag with a path other than the default |
| `--detach` | off | Re-run the agent detached from the terminal (no console on Windows), log to `agent.log`, and exit |
| `--web` | off | Also serve the [web UI](Web-UI.md) from the same process, as `clawsh web` would, for the default `hosts.toml`. Ctrl-C stops both |
| `--web-listen` | `127.0.0.1:7421` | With `--web`: loopback address of the web UI |
| `--no-open` | off | With `--web`: print the web UI link without opening a browser |

The executable is fixed here. The API only lets clients add arguments, never choose what runs.

### `clawsh agent install-service`

Installs the agent as a per-user login service; see [Installation](Installation.md#recommended-setup-run-the-agent-as-a-service).

| Flag | Default | |
|---|---|---|
| `--listen` | `:7420` | Address the service's agent listens on |
| `--claude` | `claude` | Executable, resolved to an absolute path now; fails if not found |
| `--uninstall` | off | Stop and remove the service |
| `--dry-run` | off | Print the files and commands without running anything |

Linux: `~/.config/systemd/user/clawsh-agent.service`, enabled with `systemctl --user`. macOS: `~/Library/LaunchAgents/dev.clawsh.agent.plist`, loaded with `launchctl`, logs to `agent.log`. Windows: scheduled task `clawsh-agent` at logon.

### `clawsh token`

Prints the agent's token, creating it if needed. Accepts `--token-file`.

### `clawsh hook <Event> [--listen :7420] [--token-file path]`

A Claude Code hook command (`SessionStart`, `UserPromptSubmit`, `Stop`, `Notification`, `SessionEnd`). Reads the hook JSON on stdin and reports it to the local agent, adding `CLAWSH_SESSION_ID` from the environment. It prints nothing and always exits 0, even with no agent, a bad token or bad input (errors go to stderr, 1 s timeout). It never creates the token file.

### `clawsh mcp`

An MCP stdio server with no tools, run by Claude Code through the [plugin](Plugin.md). It starts a detached agent if none answers, and announces the session to the agent. Flags are listed on the plugin page.

## Hub side

Run these anywhere. All accept `--config` (default `<config dir>/clawsh/hosts.toml`; `clawsh help` prints the exact path).

Sessions are addressed as `<host>/<id>`, where `host` is a name from `hosts.toml` and `id` is the session ID or any unique prefix of it.

### `clawsh hosts`

Checks every configured agent: health, then an authenticated call. Timeout is 3 s per host.

### `clawsh hosts add <name> <address> [flags]`

Adds an agent to `hosts.toml`, creating the file if needed, then checks the connection (a failed check only warns: the host is saved). `address` is an IP or host name, optionally with a port (`192.168.1.20`, `desk:7500`, `fe80::1`); `http://` is implied. A full `http://` or `https://` URL is kept as is. A file that doesn't parse, or an existing host with the same name, is refused and the file left alone. Comments of a hand-edited file are dropped; the previous file is kept as `hosts.toml.bak`.

| Flag | Default | |
|---|---|---|
| `--port` | `7420` | Agent port, when the address names none |
| `--token` | | Access key (`clawsh token` on that machine). Omitted: prompted for without echo, or read from the first line of stdin (`ssh desk clawsh token \| clawsh hosts add desk 192.168.1.20`). Prefer that: a flag lands in shell history and the process list |
| `--no-test` | off | Skip the connection check |

### `clawsh ls [host] [--past]`

Alias: `list`. Lists sessions on every host, or just one. Columns: `TARGET`, `NAME`, `STATUS` (`running`, `working`, `idle`, `needs_input`, `exited(code)`, or `external` for sessions announced by the [plugin](Plugin.md)), `VIEWERS`, `AGE`, `DIR`. Unreachable hosts are reported on stderr after the table.

With `--past`, each host's rows are followed by the Claude Code conversations that have ended on it (newest activity first, at most 50): `STATUS` is `past`, `TARGET` is `<host>/<claude session id>`, `NAME` the conversation's title, `AGE` its last activity and `DIR` the folder it ran in. Conversations still running in a session are listed only as that session. Hosts whose agent predates this are skipped.

### `clawsh new <host> [flags] [-- claude args...]`

| Flag | Default | |
|---|---|---|
| `--dir` | remote user's home | Working directory on the remote machine; `~` is expanded there |
| `--name` | basename of `--dir` | Session name shown in `ls` |
| `--detached` | off | Create without attaching |
| `--workspace` | off | Mark the folder as a clawsh workspace: the agent writes a `.clawsh` file (TOML: `version`, `name`) in it the first time; an existing file is never touched |

The session starts at your current terminal size.

### `clawsh run [flags] [-- claude args...]`

Like plain `claude` in the current terminal, but the session belongs to the local agent: it needs no `hosts.toml` entry, can be attached from any hub (`clawsh attach local/<id>`) and survives closing the terminal. Starts in the current directory and attaches at the current terminal size. **Ctrl-]** detaches and exits 0; when claude exits, `clawsh run` exits with its exit code. It does not start an agent: if none answers it fails with `no local agent at <url>; start one with 'clawsh agent' or 'clawsh agent install-service'`.

| Flag | Default | |
|---|---|---|
| `--name` | basename of the directory | Session name shown in `ls` |
| `--listen` | `:7420` | Address of the local agent |
| `--token-file` | per-user token file | Agent token |

`clawsh run` needs an interactive terminal: piped or scripted, it fails before creating a session. To use it in place of `claude`, use a function that falls back to plain `claude` when stdin or stdout isn't a terminal, so `claude -p ...`, pipes and scripts keep working (a plain alias would break them):

```sh
# bash / zsh
claude() { if [ -t 0 ] && [ -t 1 ]; then clawsh run -- "$@"; else command claude "$@"; fi; }
```

```powershell
# PowerShell profile
function claude {
  if ([Console]::IsInputRedirected -or [Console]::IsOutputRedirected) {
    & (Get-Command claude -CommandType Application | Select-Object -First 1) @args
  } else { clawsh run -- @args }
}
```

If the terminal closes or the connection drops after attaching, the session keeps running: reattach with `clawsh attach local/<id>`. If attaching fails before it starts, the new session is killed.

### `clawsh resume <host>/<id> [flags]`

Continues an ended conversation: the agent starts `claude --resume <id>` in the folder the conversation ran in, then attaches. `<id>` is the Claude session id from `clawsh ls --past` (a unique prefix is enough), not a clawsh session id.

| Flag | Default | |
|---|---|---|
| `--name` | the name clawsh gave the conversation, else the folder's name | Session name shown in `ls` |
| `--detached` | off | Resume without attaching |

Fails if the conversation is still running in a session (attach that one), or if its folder no longer exists.

### `clawsh attach <host>/<id>`

Alias: `a`. Takes over your terminal until you press **Ctrl-]**, the session exits, or the connection drops. Needs an interactive terminal. Terminal resizes are forwarded.

### `clawsh kill <host>/<id>`

Alias: `rm`. Asks the process to stop, forces it after 3 s, and removes the session from the agent. On Unix the whole process group gets the signal, so claude's children (MCP servers, shells) stop too.

### `clawsh web`

Serves the browser UI on `127.0.0.1:7421` and opens it. Flags: `--listen` (loopback addresses only), `--no-open`, `--config`, `--theme <clawsh|vscode|ayu>` (default `clawsh`; the display name `"VS Code"` works too) and `--appearance <dark|light|system>` (default `dark`; `system` follows the OS). See [Web UI](Web-UI.md).

### `clawsh update`

Replaces this binary with the latest release, verified against the release's `checksums.txt` (the same download the install scripts do). Run it on each machine; a running `clawsh agent` or `clawsh web` keeps the old version until you restart it, and sessions don't survive an agent restart, so the command warns when the local agent is older.

| Flag | |
|---|---|
| `--check` | Only report whether a newer version exists (`clawsh <new> is available (you have <cur>)`) |
| `--version X` | Install exactly this version, pre-releases and downgrades included |
| `--force` | Allow replacing a development build (refused otherwise) |

Installs made with npm are refused: use `npm install -g clawsh-cli@latest`. `CLAWSH_RELEASES_URL` points it at a mirror, as for the install scripts. If the binary's directory isn't writable, rerun the installer or use `sudo`. On Windows the old binary is renamed to `clawsh.exe.old` and removed on the next start.

### `clawsh version`, `clawsh help`
