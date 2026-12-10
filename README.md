# cli-agent

**Chat with an AI coding agent right at your shell prompt.**

Press `Ctrl+Space` and your prompt becomes an agent prompt. Type plain language, press Enter, and the answer streams in under your prompt. Press `Ctrl+Space` again to get your normal shell back. There's no separate app or full-screen TUI, and you don't leave your terminal.

```text
~/Code/myapp main ❯                                   ← Ctrl+Space
✦ claude [manual] ❯ why did the last command fail?
⠼ thinking… 2s
The build failed because `config.yaml` is missing the `port` key that
`server.go:42` reads at start-up. Add `port: 8080` and re-run `make`.
✦ claude [manual] ❯ add it for me                     ← Shift+Tab → acceptEdits
  ⚙ Edit config.yaml
Added `port: 8080` to config.yaml.
✦ claude [acceptEdits] ❯                              ← Ctrl+Space: back to your shell
~/Code/myapp main ❯ make
```

cli-agent drives the AI coding CLIs you already have installed and logged in to. It never asks for, stores or sees API keys: whatever subscription your vendor CLI uses is what cli-agent uses.

## Status

| | |
|---|---|
| ✅ Works today | Go core, **Claude Code** backend, **zsh** and **bash** integrations (oh-my-zsh, antidote, zinit, zplug, antigen, plain `source`; oh-my-bash, bash-it, plain `source`), **warm sessions** (the agent stays running between messages), Linux and macOS |
| 🗺️ Planned | fish, PowerShell 7 (incl. Windows) · Codex CLI, Gemini CLI, GitHub Copilot CLI, OpenCode and custom backends · Homebrew, Scoop, winget, deb/rpm, PowerShell Gallery, `install.sh` |

| Feature | zsh | bash |
|---|---|---|
| Toggle, marker, Enter sends to the agent | ✅ | ✅ |
| Shift+Tab modes, Alt+A backends | ✅ | ✅ |
| Agent-mode history, multi-line messages | ✅ | ✅ |
| Slash commands, `!cmd`, warm sessions | ✅ | ✅ |
| Terminal context, per-tab environment | ✅ | ✅ |
| ble.sh, bash-preexec, oh-my-bash, bash-it | — | ✅ |
| **Background turns** (detach with `Ctrl+Space`) | ✅ | 🗺️ later |
| **Status line** under the prompt | ✅ | 🗺️ later |
| Exit guard while a turn runs | ✅ | 🗺️ later |

Background turns, the status line and the exit guard are zsh-only for now; in bash a reply streams in the foreground.

The bash column is the milestone target: toggle and marker work today, while Enter, modes and backends, history, multi-line, slash commands and ble.sh are still landing.

## Requirements

- zsh ≥ 5.8, or bash ≥ 4.4 (macOS ships bash 3.2: `brew install bash`, then use that bash)
- [Claude Code](https://docs.claude.com/en/docs/claude-code) (`claude`) installed and logged in. Run `claude` once to check.
- Go ≥ 1.22 to build from source (until packaged releases exist)

## Install

```sh
git clone https://github.com/vitahoang/cli-agent.git ~/Code/cli-agent
cd ~/Code/cli-agent
make build
ln -sf "$PWD/bin/cli-agent" ~/.local/bin/cli-agent   # any directory on your PATH
```

Then load the plugin for your shell.

### zsh

**oh-my-zsh.** Link the repo as a custom plugin and add `cli-agent` to `plugins=(…)`, *before* `zsh-syntax-highlighting`:

```sh
ln -s ~/Code/cli-agent ~/.oh-my-zsh/custom/plugins/cli-agent
```
```zsh
# ~/.zshrc
plugins=(git zsh-autosuggestions cli-agent zsh-syntax-highlighting vi-mode)
```

**antidote** (`~/.zsh_plugins.txt`): `~/Code/cli-agent`
**zinit:** `zinit light ~/Code/cli-agent`
**zplug:** `zplug "~/Code/cli-agent", from:local`
**antigen:** `antigen bundle ~/Code/cli-agent`
**Plain zsh:** `source ~/Code/cli-agent/cli-agent.plugin.zsh`

Open a new terminal tab. Sourcing the plugin starts no process and adds under 10 ms to shell start-up. It works alongside powerlevel10k (including instant prompt), starship, vi-mode, zsh-autosuggestions and zsh-syntax-highlighting.

### bash

bash needs 4.4 or newer. macOS ships 3.2, so install a current bash first and make it your login shell (or start it by hand):

```sh
brew install bash
echo "$(brew --prefix)/bin/bash" | sudo tee -a /etc/shells
chsh -s "$(brew --prefix)/bin/bash"
```

**Plain bash:** add one line to `~/.bashrc`:

```sh
source ~/Code/cli-agent/cli-agent.plugin.bash
```

**oh-my-bash.** Link the repo into the custom folder and add `cli-agent` to `plugins=(…)` in `~/.bashrc`:

```sh
ln -s ~/Code/cli-agent ~/.oh-my-bash/custom/plugins/cli-agent
```
```bash
# ~/.bashrc
plugins=(git cli-agent)
```

**bash-it.** Link the repo into the enabled plugins and add `cli-agent` to `BASH_IT_PLUGINS`:

```sh
ln -s ~/Code/cli-agent ~/.bash_it/enabled/cli-agent.plugin.bash
```
```bash
# ~/.bashrc
BASH_IT_PLUGINS=(cli-agent)
```

Open a new terminal tab. Sourcing the plugin starts no process and adds under 20 ms to shell start-up. It works alongside starship, oh-my-bash themes, bash-it, `bash-preexec`, [ble.sh](https://github.com/akinomyoga/ble.sh) (auto-complete and syntax highlighting are muted while agent mode is on, and restored exactly when you turn it off), `set -o vi`, and `PROMPT_COMMAND` as a string or an array.

On macOS, `Alt+A` only reaches bash if your terminal sends Option as Meta: in Ghostty, iTerm2, WezTerm and kitty set Option to act as Meta/Esc, or rebind the key with `CLI_AGENT_KEY_BACKEND`.

## Quick start

1. Press `Ctrl+Space`. The prompt shows `✦ claude [manual] ❯`.
2. Type a question and press Enter. The reply streams in, and you stay in agent mode for follow-ups.
3. Press `Ctrl+Space` (or type `/exit`) to go back to your shell.

## Usage

### Keys

| Key | Agent mode off | Agent mode on |
|---|---|---|
| `Ctrl+Space` | turn agent mode on | turn it off |
| `Enter` | run the command | send the line to the AI |
| `Shift+Tab` | unchanged | next permission mode |
| `Alt+A` | unchanged | next installed backend |
| `Up` / `Down` | unchanged | agent-mode history |
| `Ctrl+J` / `Alt+Enter` | unchanged | insert a newline (multi-line message) |
| `Ctrl+C` | unchanged | stop the current reply, or clear the line |

Keys only change while agent mode is on. Turning it off restores your original bindings exactly.

One edge: an `Enter` typed while the shell is not reading the line (for example while a `!cmd` runs) arrives as a newline, so it inserts a newline in the message instead of sending it. Nothing runs as a shell command; press `Enter` again once the prompt is back.

### Commands inside agent mode

| Type | Does |
|---|---|
| `/new` | start a fresh conversation (the main one: for every shell) |
| `/resume` | list this scope's last conversations (newest first) |
| `/resume N` | switch to conversation N from that list (for every shell, like `/new`) |
| `/exit` | leave agent mode |
| `/mode [name]` | switch permission mode (no name: list modes) |
| `/agent [name]` | switch backend (no name: list installed backends) |
| `/help` | short help |
| `!cmd` | run `cmd` as a normal shell command without leaving agent mode |

Any other `/something` is passed to the AI unchanged, because backends have their own slash commands.

### Permission modes (Claude Code)

`Shift+Tab` cycles through Claude Code's own modes, in the same order as Claude's UI:

| Mode | What Claude may do without asking |
|---|---|
| `manual` *(default)* | read and search; anything else (edits, commands) is **refused** |
| `acceptEdits` | also edit files in the project |
| `plan` | read only, and answer with a plan instead of acting |
| `auto` | act on its own, with Claude Code's safety checks |

cli-agent runs the agent non-interactively, so nobody can answer a permission prompt mid-reply. An action that would need approval is refused, and you see `⚠ 1 action(s) denied in this mode (Write) — Shift+Tab to change mode`. `bypassPermissions` stays out of the cycle unless you set `allow_dangerous_modes = true`.

### Conversations

- Each backend has one **main conversation**, shared by every shell and folder, so follow-ups remember context wherever you `cd`. The backend runs in `$HOME`, and every message starts with where your shell is: `Shell location: /path (git repo /root, branch main).` `/new` starts over, for every shell.
- Prefer one conversation per folder? Set `session.scope = "folder"` (inside a git repository "folder" means the repo root). Per-folder conversations from earlier versions are kept and come back when you switch.
- Conversations are regular backend sessions, so you can reopen one in the full UI with `claude --resume <id>` (from `$HOME` for the main one). `cli-agent session` prints the scope, key and id.
- A message sent while another shell's reply is still running waits for it, showing `waiting for another tab…` in the usual status line.
- **Per-tab environment.** One main-conversation process serves every tab, and the commands it runs for a message see the environment of the tab that sent it (`export AWS_PROFILE=dev` in one tab, `prod` in another: each gets its own). A change is picked up on the tab's next message, with no restart. (The Claude process itself, with its MCP servers, keeps the environment it started with until `/new` or its idle timeout.) A variable the tab does not have is removed from its commands, even if the process inherited it from another tab. This works by rewriting each Bash command before it runs, so your own `Bash(...)` allow rules in Claude's `settings.json` do not match in the main session and you are asked each time; `cli-agent doctor` warns when you have such rules. If you rely on them, set `session.tab_env = false` (commands then see the environment the Claude process started with, and nothing is recorded).

### Status line

While the agent works, a status line under your prompt shows what it's doing:

```text
⠹ connecting… 2s    ⠼ thinking… 1s    ⠴ running Bash… 4s
```

It disappears as soon as the answer starts, and while your message waits for another tab's reply it reads `waiting for another tab…`. It is drawn the same way whether you ask in the foreground or watch a [background turn](#background-turns) (`Ctrl+Space` to detach), and is cleared before any output and before you leave. It's never shown when output isn't a terminal or `NO_COLOR` is set. Set `CLI_AGENT_NO_STATUS=1` to turn it off.

### Background turns

Agent turns that run tools can take minutes. While a reply streams, press `Ctrl+Space`: the agent keeps working and you get a shell prompt back (agent mode goes off, so Enter runs shell commands).

- **Status line.** Under the input, a dim line shows what the agent is doing: `⠼ agent · 0:42 · Bash: npm test`. If another tab's turn is running, it says `waiting for another tab`. When the turn ends it reads `✓ reply ready · Ctrl+Space` (or `✗ agent stopped · Ctrl+Space`).
- **Resume.** `Ctrl+Space` again prints what you haven't seen, then keeps streaming if the turn is still running. A finished reply is shown once, and you land in agent mode. What you had half typed is kept.
- **Stopping.** `Ctrl+C` while you are watching stops the turn, as before. Closing the tab stops it too, and its stored output is deleted. `exit` (or `Ctrl+D`) with a turn running warns once (`agent turn running; exit again to stop it`); the second one stops it.
- **Notifications.** If a turn ends while it is in the background, cli-agent sends a terminal notification (OSC 9), which Ghostty, iTerm2, WezTerm, kitty and VS Code show. Set `render.notify` to `"on"` or `"off"` to force it (default `"auto"`).
- **Platforms.** zsh on Linux and macOS. Elsewhere (bash, fish, PowerShell, Windows) a reply stays in the foreground as before.

The unseen output is kept in a private file (mode 0600) in a `turns/` folder next to the daemon's socket (that is `$XDG_RUNTIME_DIR/cli-agent/` when set; otherwise cli-agent's state folder, or `/tmp/cli-agent-<uid>/` when that path would be too long for a socket) until you have seen it or the tab closes. A folder left behind by a shell that was killed is removed by the next turn of any tab.

### Warm sessions

Starting a vendor CLI takes a few seconds (mostly connecting MCP servers). cli-agent avoids paying that on every message. When you turn agent mode on, it starts the backend in the background, and by the time you've typed your question it's ready. Follow-ups go to the same running process, so you only wait for the model itself.

```text
                      before          with warm sessions
first message         ~5.7 s          ~2.7 s   (start-up happened while you typed)
follow-up             ~5.7 s          ~1–2 s
```

- A small per-user daemon (`cli-agent daemon`) keeps one backend process per conversation. `ask` starts it on demand; you never manage it yourself.
- A process idle for 10 minutes is stopped (`daemon.idle_minutes`), and the daemon exits when it holds none. Each warm Claude process uses about 250 MB of RAM.
- Mode changes (`Shift+Tab`) are applied to the running process and **verified**. If Claude refuses one (e.g. `bypassPermissions`, which needs a launch flag), the process is restarted in the requested mode rather than silently staying in the old one.
- Each message carries your shell's current environment (PATH, credentials, config dirs), so the backend runs with the same settings as a direct call. With `session.scope = "folder"` a changed environment restarts that folder's idle process; the main conversation never restarts for it (see *Per-tab environment*).
- If the daemon can't be used, cli-agent falls back to starting the backend directly and says so in one dim line. A message that already started streaming is never re-run.
- **Upgrades don't cut replies.** After you install or rebuild cli-agent, the next message finds the daemon is an older build and asks it to step down: it finishes the replies it is streaming in other shells (Ctrl+C still works), starts nothing new, then exits, and your message (showing "connecting…" meanwhile) is answered by a fresh daemon. A daemon from a *newer* cli-agent is left alone; the older binary answers without warm sessions. `cli-agent doctor` says which case you're in.
- Warm sessions need Linux or macOS. Set `CLI_AGENT_NO_DAEMON=1` to always start the backend directly, or `CLI_AGENT_NO_WARM=1` to skip pre-warming on `Ctrl+Space`.

```sh
cli-agent daemon status   # its build, and warm processes: conversation key, backend, mode, idle time
cli-agent daemon stop     # stop the daemon and every warm process
```

### Terminal context

So that "why did that fail?" works, each message carries a little context:

- inside **tmux**: the last 50 lines of the pane (at most 8 KB)
- otherwise: the last command you ran and its exit code

Obvious secrets are redacted before anything is sent (see [Privacy and security](#privacy-and-security)). Turn context off with `cli-agent config set context.enabled false`.

## Configuration

### Config file

`~/.config/cli-agent/config.toml` (or `$XDG_CONFIG_HOME/cli-agent/config.toml`; `%APPDATA%\cli-agent\config.toml` on Windows; override the path with `CLI_AGENT_CONFIG`). Every key is optional.

```toml
default_backend = "claude"          # backend used when agent mode turns on
allow_dangerous_modes = false       # true adds e.g. Claude's bypassPermissions to the Shift+Tab cycle

[default_mode]
claude = "manual"                   # starting mode per backend

[context]
enabled = true                      # send terminal context with each message
max_lines = 50
max_bytes = 8192

[daemon]
idle_minutes = 10                   # stop a warm backend process after this long unused

[session]
scope = "main"                      # one conversation per backend for every shell; "folder": one per folder
tab_env = true                      # main session: run each tab's commands with that tab's environment (false: the environment Claude started with)

[render]
cold_cache_note = 2000              # on a TTY, note when a reply built the prompt cache (writes above this many tokens); 0 = off
notify = "auto"                     # background turn: terminal notification (OSC 9) when a reply is ready or the agent stopped while you were elsewhere. "auto": only in Ghostty, iTerm2, WezTerm, kitty (detected from TERM_PROGRAM, GHOSTTY_RESOURCES_DIR, KITTY_WINDOW_ID, WEZTERM_PANE, TERM=xterm-kitty) and VS Code; "on": always; "off": never

[backends.claude]
mcp = true                          # false: start Claude without MCP servers (faster cold start)
model = ""                          # e.g. "sonnet" or "haiku"; empty = Claude Code's default
```

```sh
cli-agent config path               # where the file is
cli-agent config get context        # read a key or table
cli-agent config set context.enabled false
cli-agent config edit               # open in $VISUAL / $EDITOR
```

`config set` rewrites the file, so comments in it are not preserved. Use `config edit` if you keep comments.

### Shell settings

Set these before the plugin loads, e.g. above `plugins=(…)` in `~/.zshrc` or `~/.bashrc`.

| Variable | Default | Meaning |
|---|---|---|
| `CLI_AGENT_KEY_TOGGLE` | `'^@'` (Ctrl+Space) | toggle key, zsh `bindkey` notation |
| `CLI_AGENT_KEY_MODE` | `'^[[Z'` (Shift+Tab) | next-mode key |
| `CLI_AGENT_KEY_BACKEND` | `'^[a'` (Alt+A) | next-backend key |
| `CLI_AGENT_COLOR` | `208` | marker colour (256-colour index) |
| `CLI_AGENT_BIN` | `cli-agent` on PATH | path to the binary |
| `CLI_AGENT_NO_STATUS` | unset | `1` hides the status line (zsh) |
| `CLI_AGENT_NO_WARM` | unset | `1` skips pre-warming the backend when agent mode turns on |
| `CLI_AGENT_NO_DAEMON` | unset | `1` never uses warm sessions (start the backend directly every time) |

The three key variables use the shell's own notation: zsh `bindkey` (`'^@'`, `'^[[Z'`, `'^[a'`) in zsh, readline (`'\C-@'`, `'\e[Z'`, `'\ea'`) in bash. The defaults are the same keys in both.

## Privacy and security

- **No credentials.** cli-agent runs your vendor CLI as you, with your normal environment and config, so it uses the login you already have. It never reads, stores or forwards API keys or tokens.
- **No telemetry.** cli-agent itself sends nothing anywhere. Your messages go only to the backend CLI you chose, and from there to that vendor.
- **Not visible in `ps`.** Messages and terminal context are passed to the backend on stdin, never as command-line arguments.
- **Secrets redacted from context**, before sending:
  - `PASSWORD=…`, `API_TOKEN=…` and similar assignments, including `export` lines and JSON/YAML/Python keys
  - `Authorization: Bearer/Basic` headers
  - passwords in URLs (`postgres://user:…@host`)
  - private-key blocks and JWTs
  - `--password`/`--token` style flags, `mysql -p…`, `curl -u user:…`
  - common key prefixes (`sk-ant-`, `sk-`, `ghp_`, `github_pat_`, `AKIA`/`ASIA`, `xox?-`, `AIza`)

  Redaction is best-effort. If your scrollback may hold secrets in other shapes, turn context off.
- **Terminal-safe output.** Escape sequences in model output (clipboard writes, title changes, screen clears) are stripped before printing.
- **Local files** live under `~/.local/state/cli-agent/` (mode 0600/0700): conversation ids and agent-mode history. Agent-mode lines never go into your shell's `$HISTFILE`.
- **Recorded tab environments** (main conversation): each message writes its tab's exported variables to `~/.local/state/cli-agent/env/` (folder 0700, files 0600, written atomically), secrets included, because that is what the tab's commands need. A tab's file is deleted once its shell has exited (checked at each write); values are never logged or shown. The Claude process gets them through a Bash `PreToolUse` hook passed in its own `--settings` (`cli-agent hook bash-env`), which only prefixes the command with `. env/current.sh` (and an `unset` of inherited variables the tab does not have, by name): it approves nothing, so permission modes apply as before.
- **Warm-session daemon** listens on a unix socket in `$XDG_RUNTIME_DIR/cli-agent/` (directory 0700, socket 0600) and checks the connecting process's user id (SO_PEERCRED / LOCAL_PEERCRED), so only your own user can talk to it. It logs nothing; your messages and environment are held only in memory, for the request.
- **Typed lines are never run by accident.** While agent mode is on, the only way a line runs as a shell command is the explicit `!cmd`.

## CLI reference

The shell integration calls these; they're also handy on their own.

```text
cli-agent ask [--backend B] [--mode M] [--last-cmd S] [--last-exit N] (--stdin | -- MSG...)
cli-agent backends          # backend<TAB>installed|missing, default first
cli-agent modes B           # B's permission modes, default first
cli-agent session           # the conversation's scope, key and id
cli-agent reset             # forget the conversation (the main one: for every shell)
cli-agent resume [--backend B] [N]   # list recent conversations of this scope, or switch to number N
cli-agent warm [--backend B] [--mode M]   # pre-start the conversation's warm backend (used by Ctrl+Space)
cli-agent daemon status|stop
cli-agent config path|get K|set K V|edit
cli-agent version
```

`ask` exit codes: `0` reply received · `1` backend error or busy · `2` usage error · `3` backend not installed or not logged in · `130` interrupted.

## Troubleshooting

**Ctrl+Space does nothing.** Your input method or desktop may own it (IBus/fcitx, macOS input sources). Rebind it with `CLI_AGENT_KEY_TOGGLE='^G'`, or free the key in your IME settings. In tmux, Ctrl+Space works unless it's your tmux prefix.

**Alt+A types `å` (macOS).** Set your terminal's Option key to send Meta/Esc, or rebind `CLI_AGENT_KEY_BACKEND`.

**The first message after a while takes a few seconds to start.** That's the backend CLI starting up (mostly connecting your MCP servers). Warm sessions hide it while you type, and later messages reuse the running process. If every message is slow, check `cli-agent daemon status`: an empty list after a message means warm sessions aren't being used (e.g. `CLI_AGENT_NO_DAEMON` is set, or you're not on Linux/macOS). To make cold starts faster, set `backends.claude.mcp = false`.

**`(warm session unavailable: …)`.** cli-agent couldn't use the daemon and started the backend directly instead. The message is still answered. `cli-agent daemon stop` resets it.

**`could not apply mode "…"`.** The backend refused the permission mode and couldn't be restarted in it. Pick another mode with `Shift+Tab`.

**`✗ … You've hit your … limit`.** That's your vendor's usage limit, passed through. Wait for it to reset.

**`✗ claude is not installed`** or **`run: claude auth login`.** Install or log in to the vendor CLI. cli-agent uses its login as-is.

**`⚠ action(s) denied in this mode`.** The agent tried something your current mode doesn't allow. Press `Shift+Tab` to change mode and ask again.

**Highlighting or the marker looks wrong.** Load `cli-agent` before `zsh-syntax-highlighting`.

**`cli-agent: needs bash >= 4.4`.** You are in an older bash (macOS ships 3.2). Install a current one with `brew install bash` and start it, or keep using zsh.

**In bash, `Ctrl+Space` or `Shift+Tab` does nothing.** Another readline binding may own the key; rebind it with `CLI_AGENT_KEY_TOGGLE='\C-g'` (readline notation) in `~/.bashrc`, above the `source` line.

## How it works

```text
zsh (shell/cli-agent.zsh)              cli-agent ask (Go)                  cli-agent daemon (per user)            vendor CLI
  Ctrl+Space ──warm (background)──▶   config, conversation lock,  ──unix──▶  one warm process per   ──stdin──▶  claude -p --input-format stream-json …
  Enter ─────ask──────────────────▶   terminal context + redaction  socket   conversation, idle reaper ◀─JSONL──
                                      status line + renderer      ◀─events─  verified mode changes
                                      (falls back to a direct `claude -p` when the daemon is unavailable)
```

The shell layer is thin: keys, marker and Enter handling. Everything else lives in the `cli-agent` binary, so bash, fish and PowerShell integrations can share it. Each backend is an adapter that builds the vendor's headless command and maps its streaming JSON into a common set of events (text, tool, status, denied, error, done).

Design docs live in [`docs/`](docs/): the [spec](docs/specs/2026-12-01-cli-agent-design.md), the [glossary](docs/GLOSSARY.md), [ADRs](docs/adr/) and [plans](docs/plans/).

## Roadmap

| Milestone | Scope | State |
|---|---|---|
| **1. Core + Claude + zsh** | Go core, Claude Code backend, zsh integration, terminal context with redaction, status line | ✅ done |
| **Warm sessions** | background daemon keeps the backend running between messages, pre-warmed when agent mode turns on; idle timeout | ✅ done |
| **2. More shells** | bash (≥ 4.4, with ble.sh support), fish (≥ 3.4), PowerShell 7.2+ on Windows, macOS and Linux | bash ✅ · fish and PowerShell planned |
| **3. More backends** | Codex CLI, Gemini CLI, GitHub Copilot CLI, OpenCode, and user-defined custom backends; each with its own native permission modes; `Alt+A` / `/agent` to switch | planned |
| **4. Releases** | GoReleaser builds; Homebrew, Scoop, winget, deb/rpm, PowerShell Gallery; `install.sh` / `install.ps1` with `--dry-run` and `--uninstall`; CI on Linux, macOS and Windows | planned |

Later ideas: terminal context from Kitty, WezTerm and Ghostty scrollback (not only tmux), Markdown rendering for replies, a demo GIF, more backends (Cursor, Aider, Qwen, Amp) and shells (nushell).

The order and details come from the [design spec](docs/specs/2026-12-01-cli-agent-design.md#9-delivery-order-user). Suggestions are welcome in issues.

## Development

```sh
make build     # bin/cli-agent
make check     # go vet, Go tests, zsh and bash integration tests (zpty), start-up budget test, e2e
make e2e       # end-to-end only: real plugin + binary + daemon, fake claude
make e2e-real  # smoke test against the real Claude Code (uses your login and a little quota)
make fmt
```

- The zsh tests drive a real interactive zsh through `zpty` with a fake `cli-agent`, including one run with zsh-autosuggestions, zsh-syntax-highlighting and oh-my-zsh's vi-mode loaded.
- The bash tests (`shell/test/run-bash.zsh`) do the same for bash: `T_BASH=<path>` picks the bash under test (CI runs them on 4.4 and on the current bash) and `T_BLESH=1` sources ble.sh first, from `~/.local/share/blesh`. `shell/test/startup.zsh` measures the start-up budget of both shells.
- The end-to-end tests (`test/e2e`) run the real plugin, binary and daemon in a pty against a fake `claude` (`test/e2e/fakeclaude`) that starts slowly like the real one: they check that pre-warmed replies skip the start-up, that one process serves a conversation, that toggling prints no job noise, that the daemon outlives a closed tab, and `/new`, Shift+Tab and Ctrl+C. They also cover background turns: backgrounding and replay, the status line step, cross-tab waiting, closing the tab, and the notification.
- Backend adapters are tested against **recorded real runs** of each vendor CLI (`internal/backend/*/testdata`), scrubbed of personal data.

## License

[MIT](LICENSE)
