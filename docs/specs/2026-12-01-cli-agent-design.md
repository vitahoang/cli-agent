# cli-agent — design spec

Status: approved by the user 2026-12-01 · Date: 2026-12-01 · Terms: see [GLOSSARY](../GLOSSARY.md)

Markers: **[user]** = decided by the user · **[builder]** = Claude's call, open to change.

## 1. Intent

Chat with an AI coding agent directly at your shell prompt, in any terminal, without opening a separate app or TUI. One key flips the prompt into **agent mode**; you type plain language, press Enter, and the answer streams inline under your prompt. You stay in agent mode for follow-ups, and the same key returns you to a normal shell. **[user]**

Why: today, asking Claude means launching the full Claude Code UI, which takes over the terminal. The user wants something that is always one key away inside Ghostty (and, for other people, inside whatever terminal and shell they use) and that works with whichever AI subscription they have. **[user]**

The project is public on GitHub, under the name `cli-agent`, MIT licensed, for other people to install. **[user]**

## 2. Goals

1. **Agent mode toggle**: `Ctrl+Space` by default, rebindable. A marker shows the state, e.g. `✦ claude [manual] ❯`. **[user]**
2. **Inline streaming replies**: text appears as it arrives. Tool calls show as dim one-liners (`⚙ Bash ls -la`). After the reply you return to the prompt, still in agent mode. **[user]**
3. **Conversation continuity** per (folder, backend). `/new` starts fresh and `/exit` leaves agent mode. **[user]** Scoping by backend as well as folder is **[builder]**, needed because sessions cannot be shared across vendors.
4. **Permission modes**: each backend's own modes, under their native names. `Shift+Tab` cycles only the modes the active backend supports. See [ADR 2](../adr/0002-native-permission-modes.md). **[user]**
5. **Backends** in v1: Claude Code, Codex CLI, Gemini CLI, GitHub Copilot CLI, OpenCode, plus a user-defined *custom* backend. Each uses its own vendor login, so `cli-agent` never handles API keys. See [ADR 3](../adr/0003-vendor-cli-auth-only.md). **[user]**
6. **Switching backend**: a default in config, `/agent <name>` inside agent mode, and `Alt+A` to cycle through the installed backends. The marker shows the active backend. **[user]**
7. **Terminal context**: send about the last 50 lines of output when they can be read (tmux, Ghostty, Kitty, WezTerm). Otherwise send the last command and its exit code. Can be turned off in config. **[user]**
8. **Shells**: zsh, bash, fish, PowerShell 7 (on Windows, Linux and macOS). **[user]**
9. **Operating systems**: Linux, macOS, Windows. **[user]**
10. **Install routes [user]**:

    | Shell | Routes |
    |---|---|
    | zsh | oh-my-zsh, antidote, zinit, zplug, antigen, plain `source` |
    | bash | oh-my-bash, bash-it, plain `source` |
    | fish | fisher |
    | PowerShell | PowerShell Gallery module (`Install-Module cli-agent`) |

    The binary ships via Homebrew, Scoop, winget, deb/rpm and GitHub Releases. An `install.sh` (and `install.ps1`) detects the OS, shell and plugin manager, and supports `--dry-run`.
11. **Config**: TOML at `~/.config/cli-agent/config.toml` (`%APPDATA%\cli-agent\config.toml` on Windows), plus a `cli-agent config` command. **[user]**

## 3. Non-goals (v1)

- Cursor agent, Aider, Qwen, Amp, nushell, `cmd.exe`. Out of scope for v1, though the custom backend can cover some of them. **[user]**
- A full-screen TUI, or replacing the backends' own interactive UIs.
- Answering a backend's permission prompts inline. In headless mode anything not pre-approved is refused and reported (see §6.4). **[builder]**
- Code signing / notarization (macOS, Windows Authenticode) — not in v1. **[user]** The README explains Gatekeeper/SmartScreen workarounds; Homebrew/Scoop installs mostly avoid them.
- Global (desktop-wide) hotkeys or a drop-down terminal. Ghostty's quick terminal is unavailable on GNOME anyway.

## 4. Anti-goals

- Never store, read or proxy API keys or tokens.
- Never run a typed line as a shell command while agent mode is on, or send it to an AI while agent mode is off.
- Never break the user's prompt theme (powerlevel10k, starship, oh-my-posh) or their other plugins (vi-mode, zsh-syntax-highlighting, zsh-autosuggestions, PSReadLine, ble.sh).
- No telemetry.

## 5. Constraints

- Core written in Go: one static binary per OS/arch, released with GoReleaser. See [ADR 1](../adr/0001-go-single-binary-core.md). **[user]**
- The shell integrations contain no business logic. They only handle keys, the marker and Enter, and call `cli-agent`.
- Start-up must stay invisible. Sourcing an integration must add at most 20 ms to shell start-up, which rules out spawning the binary on load. **[builder]**
- It must work over SSH and inside tmux.
- Development machine: Ubuntu, GNOME on Wayland, Ghostty 1.4, zsh with oh-my-zsh, powerlevel10k and vi-mode. Go, fish, pwsh and brew are not installed yet.

## 6. Design

### 6.1 Components

```
shell integration (zsh | bash | fish | pwsh)            core: cli-agent (Go)
  keys: Ctrl+Space, Shift+Tab, Alt+A, Enter   ──exec──▶  cli-agent ask --backend B --mode M -- <msg>
  marker (PREDISPLAY / prompt hook / PSReadLine)          cli-agent reset | session | backends | modes B
  state per shell: on/off, backend, mode                  cli-agent config | context | version
                                                          adapters/ claude codex gemini copilot opencode custom
```

The shell keeps three variables (on/off, backend, mode) for the life of the shell. Everything else lives in the core.

### 6.2 Core CLI

| Command | Behaviour |
|---|---|
| `cli-agent ask --backend B --mode M [--context FILE] -- MSG` | Sends MSG, streams the rendered reply and exits with the backend's exit code. |
| `cli-agent reset [--backend B]` | Forgets this folder's conversation for B. |
| `cli-agent session [--backend B]` | Prints the stored session id, or nothing. |
| `cli-agent backends` | Lists backends with `installed` / `missing`, the default first. The shells use this for `Alt+A`. |
| `cli-agent modes B` | Prints B's modes, one per line, default first. The shells use this for `Shift+Tab`. |
| `cli-agent config [get K | set K V | path | edit]` | Reads and writes the config. |
| `cli-agent init <shell>` | Prints the integration script for `eval` / `Invoke-Expression`. Plugin-manager files simply source the bundled script. **[builder]** |

### 6.3 Backend adapter contract

Each adapter declares:

- its binary name
- its modes (native names), default mode and the flags for each mode
- how to build the headless command for a new session and for a resumed one, and whether the session id is *preset* or *reported from the stream*
- how to parse its streaming output into events: `text`, `tool`, `denied`, `error`, `session`, `done`

The renderer only sees those events. Per-backend facts are in §7.

The custom backend is defined in config with a command template (`{prompt}`, `{session}`, `{mode}`), an output format (`text` or `jsonl` with field paths), and an optional list of modes.

### 6.4 Behaviour details

- **Mode at start**: each backend starts in its default mode, the most restrictive non-plan one, e.g. Claude `manual`. Switching backend resets to that backend's default. The mode is per shell and is not persisted. **[builder]**
- **Refused actions**: when the backend refuses an action because no one could approve it, the core prints `⚠ N action(s) denied in this mode (Write, Bash) — Shift+Tab to change mode`. **[builder]**
- **Ctrl+C** during a reply stops the backend process and returns to the prompt, still in agent mode. **[builder]**
- **History**: lines sent to the AI are not added to shell history, but agent mode keeps its own history, recalled with Up while in agent mode. **[builder]**
- **Syntax highlighting and autosuggestions** are muted while agent mode is on, so English isn't shown as an error. **[builder]**
- **Session storage**: one file per (folder, backend) under `$XDG_STATE_HOME/cli-agent/sessions/` (`%LOCALAPPDATA%` on Windows). A session is saved only after a successful first reply. **[builder]**
- **Terminal context source order**: tmux `capture-pane`, then Kitty `get-text`, then WezTerm `get-text`, then Ghostty (if it exposes scrollback), then the last command and exit code recorded by the shell hook. It is sent as a fenced block before the message, labelled as context. **[builder]**
- **Missing backend**: `/agent codex` when Codex isn't installed prints an install hint and keeps the current backend.

### 6.5 Keys

| Key | Off | On |
|---|---|---|
| `Ctrl+Space` (`^@`) | toggle on | toggle off |
| `Shift+Tab` (`^[[Z`) | the shell's usual action | next mode |
| `Alt+A` | the shell's usual action | next installed backend |
| `Enter` | run the command | send to the AI |

Every key can be rebound in config. In vi-mode shells the keys are bound in insert and command keymaps. **[builder]**

## 7. Backends

Research date: 2026-12-01.

- **Claude Code** was verified first-hand: `claude --help` v2.1.333 and live runs.
- **The other four** come from official docs as seen through search excerpts. Direct page fetches weren't available from the research environment. Rows marked **(unverified)** must be confirmed before that adapter is built.
- **Rule [builder]:** every adapter is built test-first against a **recorded real JSONL run** of that CLI, stored as a test fixture. We never build from documentation alone.

| | Claude Code | Codex CLI | Gemini CLI | Copilot CLI | OpenCode |
|---|---|---|---|---|---|
| Headless | `claude -p` | `codex exec` | `gemini -p` | `copilot -p` | `opencode run` |
| Stream | `--output-format stream-json --verbose --include-partial-messages` | `--json` (JSONL) | `--output-format stream-json` | `--output-format json` (JSONL, events unverified) | `--format json` |
| Token deltas | yes | no (whole `agent_message` per item) | yes, `delta:true` (unverified) | unknown | no (whole `text` parts) |
| New session | preset `--session-id <uuid>` | read `thread.started.thread_id` | read `init.session_id` | `--session-id` (semantics unverified) | read `sessionID` on first event |
| Resume | `--resume <id>` | `codex exec resume <id> <prompt>` | `--resume <id>` | `--resume=<id>` (with `-p` unverified) | `--session <id>` |
| Native modes (cycle order, default first) | `manual`, `acceptEdits`, `plan`, `auto` | `read-only`, `workspace-write` (`--sandbox`) | `default`, `auto_edit`, `plan` (`--approval-mode`) | To be settled from the real CLI in milestone 3 (see below) | `default` (config rules; `ask` is auto-rejected) |
| Dangerous modes (opt-in only) | `bypassPermissions` | `danger-full-access` | `yolo` | `--allow-all` | `--dangerously-skip-permissions` / v2 `--auto` |
| Unapproved action, headless | denied, `system/permission_denied` event, listed in `result.permission_denials`, exit 0 (verified) | refused; exec never prompts | refused (unverified) | needs `--allow-all-tools` or it would prompt (unverified) | auto-rejected |
| Auth | Claude subscription OAuth / API key | ChatGPT login / API key (`CODEX_API_KEY` overrides the login) | API key, Vertex, Code Assist Std/Ent. Personal Google login ended 2026-06-18 (reported) | Copilot subscription; fine-grained PAT | any provider via `opencode auth login` |
| Gotchas | Pass `--permission-prompts none` so it never waits for a host. Use stdin `</dev/null`. SessionStart hooks add extra events (ignore unknown types). | Needs `--skip-git-repo-check` outside git. Schema isn't versioned; parse defensively. | Headless needs cached credentials. | A VS Code shim also named `copilot` exists: detect it and say "install the real Copilot CLI". | v1 and v2 differ: detect the version. |

Consequences for the design **[builder]**:

- **Session id.** The adapter contract has two options. The adapter either *presets* a session id (Claude) or *reports* it from the stream (the others). The core stores it after the first successful reply.
- **Rendering.** Backends without token deltas print each message as it completes. The renderer shows a spinner until the first text arrives.
- **Dangerous modes** stay out of the `Shift+Tab` cycle unless `allow_dangerous_modes = true` in config. When enabled, they come last in the cycle and are shown in red.
- **Copilot and Gemini ship in v1 as *experimental*. [user]**
- **Reuse existing logins, like herdr. [user]** `cli-agent` runs the vendor CLI as the user, with the user's real `HOME`, environment and config dirs (`~/.claude`, `~/.codex`, `~/.copilot`, …), so whatever is already logged in just works. It never asks the user to log in again through `cli-agent` and never copies or moves credential files. If a backend reports it isn't logged in, `cli-agent` prints that vendor's own login command (e.g. `codex login`) and stops.
- **Copilot modes.** Copilot has no read-only headless mode that we've confirmed. Its mode list is decided in milestone 3 from the real CLI's `--help`, then shown to the user before it's built. Until then Copilot is listed as *experimental*.
- **Gemini auth.** The README must say Gemini CLI now needs an API key, Vertex, or a Code Assist Standard/Enterprise plan. (The `agy` "Antigravity CLI" could be a later backend.)

## 7a. Settled details (from the builder check)

All **[builder]** unless marked otherwise.

**Loading and keys**

1. **Loading.** Plugin files source the bundled `shell/cli-agent.<shell>` script directly, with no binary spawn. `eval "$(cli-agent init zsh)"` is a convenience for Homebrew/Scoop users and is allowed to cost one spawn. The 20 ms budget applies to the sourced route, measured warm with `zsh -i -c exit` (hyperfine, 10 runs) and compared with the plugin removed.
2. **Key overrides** are shell variables set before loading (`CLI_AGENT_KEY_TOGGLE`, `CLI_AGENT_KEY_MODE`, `CLI_AGENT_KEY_BACKEND`), written in each shell's own key notation. TOML holds only what the core uses. On a collision, the user's variable wins. The README lists known collisions: PSReadLine `Ctrl+Space` = MenuComplete, and `Alt+A` types `å` on macOS unless Option is set to send Meta.

   On GNOME the default input-source switch is `Super+Space`, so `Ctrl+Space` is usually free.

**Typing in agent mode**

3. **Agent-mode line.** An empty line does nothing. Multi-line input works with `Alt+Enter` / `Ctrl+J`, which insert a newline.
4. **Slash commands:** `/new`, `/exit`, `/agent [name]`, `/mode [name]`, `/help`. An unknown `/foo` is sent to the AI unchanged, because the backends have their own slash commands.

   **`!cmd` runs `cmd` as a shell command** without leaving agent mode. This is an explicit escape and does not violate the anti-goal, which is about *implicit* routing.

**Conversations**

5. **Folder** means the git repo root if inside one, otherwise the physical `$PWD` (symlinks resolved). `cd` within the same repo keeps the conversation.
6. Sessions never expire locally. If resume fails, the core prints `previous conversation unavailable, starting a new one`, starts fresh and replaces the stored id.
7. **Concurrency.** Shells in the same folder with the same backend share one conversation. The core takes a per-session lock file, and a second `ask` waits up to 2 s and then reports `conversation busy in another shell`.
8. **Mode change mid-conversation.** The new mode is passed on the next resume. If a backend can't change mode on resume, its adapter declares that, and the core starts a new session with a one-line note.

**Permissions and exit codes**

9. **Default mode.** Each backend starts in its most restrictive non-plan mode, matching the user's choice of Claude `manual`. `default_mode.<backend>` in config overrides it. The per-shell `Shift+Tab` choice still isn't persisted.
10. **`$?`** The shell integrations leave `$?`, the prompt status and the "last command" untouched, so an agent turn never looks like a failed command. `cli-agent ask` exit codes:
    - 0: reply received (denials are reported as text)
    - 1: backend error
    - 2: usage error
    - 3: backend missing or not logged in
    - 130: Ctrl+C

**Rendering**

11. **Rendering in v1.**
    - Streamed text is printed as-is. Markdown is not converted, except that code fences are dimmed.
    - Tool calls appear as one-liners; tool output isn't shown. Thinking and cost aren't shown either.
    - `NO_COLOR` and non-TTY output drop the ANSI codes.
    - **Terminal control sequences from the model are stripped** (ESC/CSI/OSC sequences, C0 except `\n` `\t` `\r`, C1) from text, tool lines, errors and denied names, so echoed file or web content can't write the clipboard (OSC 52), retitle or clear the terminal. "As-is" above means no Markdown conversion, not raw bytes. Added after the T3–T4 review.

**Terminal context**

12. **Context** is on by default, as the user decided. It is sent with every message, capped at 50 lines and 8 KB. Obvious secrets are redacted before sending: `KEY=`/`TOKEN=`/`PASSWORD=`-style assignments, `Bearer …`, and AWS/GitHub/OpenAI/Anthropic key prefixes.
13. On plain Ghostty (no tmux) the fallback of last command plus exit code is normal and acceptable in v1. Over SSH, only the local machine's context is used.

**Agent-mode history**

14. Agent-mode history is stored in `$XDG_STATE_HOME/cli-agent/history`, global, mode 0600. It holds the last 1000 lines. Recall works across shells.

**Ctrl+C**

15. Ctrl+C kills the backend's process group (a job object on Windows). A first-turn session id that was already reported is kept, so a follow-up can resume. While editing a line, Ctrl+C clears it and stays in agent mode.

**Custom backend**

16. The custom backend lives in `[backends.<name>]` tables, and there can be several.
    - Its template is an argv array, never run through a shell, with `{prompt}`, `{session}` and `{mode}` placeholders.
    - Modes map to extra argv via `modes.<name> = [...]`.
    - JSONL field paths use dot notation (`event.delta.text`), with one path per event type.
    - Secrets belong in env vars, not in the template.

**Environment and versions**

17. The user's environment is passed through unchanged. `cli-agent` neither reads nor logs credentials.
18. **Versions.** "Installed" means on PATH and not a known shim (the VS Code `copilot` shim). A login check runs only when a call fails, which then shows an install or login hint. When the output can't be parsed, the core falls back to printing the raw text and shows a `--debug` hint. Each adapter documents the CLI version its fixture was recorded with.

**Shells and the marker**

19. **Shells.** bash ≥ 4.4, so macOS users need Homebrew bash (the README says so). PowerShell 7.2+ only; Windows PowerShell 5.1 is excluded. fish ≥ 3.4. zsh ≥ 5.8.
20. **Marker** placement:
    - zsh: `PREDISPLAY`, so the theme prompt is untouched.
    - bash: prefix on `PS1` (or a ble.sh prompt hook).
    - fish: wrap `fish_prompt`.
    - pwsh: wrap the `prompt` function.

    The "never break themes" test matrix in CI covers p10k (instant prompt on), starship, oh-my-posh, vi-mode, zsh-syntax-highlighting, zsh-autosuggestions and PSReadLine, at their latest versions.
21. **Milestone 1 replaces the prototype** (`prototype/`: zsh, Claude only, the same keys and slash commands). Nothing is migrated, since prototype sessions are throwaway. Each milestone is done when its plan's tests are green in CI and it has been tried by hand in Ghostty on the dev machine.

**Repository and installers**

22. Until the owner is known, the module path is `github.com/vitahoang/cli-agent`, a placeholder that is replaced in one commit. Checking that the name is free on PS Gallery, winget and Homebrew is a milestone 4 task.
23. `install.sh` and `install.ps1`:
    - install the binary into `~/.local/bin` (or the platform equivalent), with no sudo
    - add one clearly marked block to the rc file after showing it, or print it with `--dry-run`
    - never install backend CLIs
    - `--uninstall` removes exactly that block and the binary

## 8. Repository and release

```
cmd/cli-agent/          main
internal/               config, session, render, context, backend/<name>
shell/                  cli-agent.zsh  cli-agent.bash  cli-agent.fish  CliAgent.psm1
cli-agent.plugin.zsh    (root; for oh-my-zsh/antidote/zinit/zplug/antigen)
cli-agent.plugin.bash   (oh-my-bash / bash-it)
conf.d/cli-agent.fish   functions/  (fisher layout)
install.sh install.ps1  .goreleaser.yaml  .github/workflows/
docs/                   spec, plans, ADRs, glossary
```

GitHub owner and push are deferred until the user says so. **[user]**

## 9. Delivery order [user]

1. Go core with Claude and the zsh integration, replacing the prototype the user runs today.
2. bash, fish, PowerShell.
3. Codex, Gemini, Copilot, OpenCode, custom.
4. Release channels: GoReleaser, Homebrew, Scoop, winget, deb/rpm, PowerShell Gallery, `install.sh`/`install.ps1`.

## 10. Left to the builder

- Internal package layout, the exact marker glyph and colours.
- TOML key names, as long as they are documented and `cli-agent config` covers them.
- How each shell renders the marker (zsh `PREDISPLAY`, bash `PS1` prefix with ble.sh when present, fish `fish_prompt` wrapper, PowerShell PSReadLine `ExtraPromptLineCount`/prompt function).
- The testing approach per shell: zsh `zpty`, bash `expect`-like PTY tests in Go, fish/pwsh run in CI.

The prototype (zsh + jq, Claude only) is kept in `prototype/` as a reference and is removed once milestone 1 replaces it.

## 11. Warm sessions (added 2026-12-01, after milestone 1)

**Why [user]:** every message paid ~3 s of `claude` start-up (≈2 s of it connecting MCP servers). The user: "nếu đẹp thì chỉ mất lần đầu thôi" — only the first message should pay it.

Measured on the dev machine (Claude Code 2.1.333): a cold `claude -p` reaches `init` at 2.6 s; a warm `claude -p --input-format stream-json` process answers a second turn with `init` at 0.05 s and first text at ~1.8 s (model time only). A live permission-mode change works via the control request `set_permission_mode`; `interrupt` stops a turn in ~10 ms and the process survives (the turn ends with `result/error_during_execution`). RSS ≈ 255 MB per warm process.

Decisions [user accepted the recommendations]:
1. **Daemon.** (See [ADR 4](../adr/0004-warm-session-daemon.md).) A per-user background process `cli-agent daemon`, started on demand by `ask`/`warm`, listening on a unix socket `$XDG_RUNTIME_DIR/cli-agent/daemon.sock` (fallback: the state dir), directory mode 0700. It holds one warm backend process per conversation (folder + backend). The shells don't talk to it; `cli-agent ask` stays the only entry point, so bash/fish/PowerShell need nothing extra. Windows (named pipe) comes with M2; until then Windows uses the cold path.
2. **Pre-warm on toggle.** Turning agent mode on runs `cli-agent warm --backend B --mode M` in the background (never blocks the prompt; nothing at source time). The plugin also warms after a backend switch (`Alt+A`, `/agent`) and after `/new`. `CLI_AGENT_NO_WARM=1` turns pre-warming off.
3. **Idle timeout** 10 minutes per warm process (`daemon.idle_minutes`); the daemon exits when it holds none. Turning agent mode off doesn't kill anything.
4. **Ctrl+C** sends the backend's interrupt control; if the turn hasn't ended within 2 s the warm process is killed and the next message starts cold. A second Ctrl+C makes `ask` stop waiting 2 s later (exit 130). A Ctrl+C before the turn was sent (while the daemon starts, or before it accepted the ask) ends `ask` with 130 and nothing runs, warm or cold.
5. **Fallback.** If the daemon can't be reached or started, `ask` runs the backend cold exactly as before and prints one dim line `(warm session unavailable: <reason>)`. `CLI_AGENT_NO_DAEMON=1` always runs cold.

Builder's calls:
- MCP stays on by default (with warm processes its cost is paid once, during pre-warm); `backends.claude.mcp = false` adds `--strict-mcp-config`. `backends.claude.model` passes `--model` (default: unset).
- Mode change on a warm process uses the control request; backend change or a different conversation uses a different warm process.
- The per-conversation lock (§7a-7) still serialises turns; the daemon additionally refuses a second concurrent turn on the same warm process.
- Prompts and terminal context travel over the socket (never argv); the socket is reachable only by the user (0700 dir, and the daemon checks peer uid via SO_PEERCRED on Linux / getpeereid on macOS).
- A warm process that dies is dropped; the next turn starts a new one (resuming the stored session id).
- `cli-agent daemon status|stop` for inspection.

Settled while hardening (final review):
- **Pending id.** Without a stored session id, `warm` presets a new one and stores it as `<key>.pending`; the next ask uses it as its new session so it finds the warm process. `warm` takes no conversation lock (it never runs a turn; a `busy` answer leaves no pending id it just made up). Once a turn reached the backend (cold: the process started; warm: the daemon's `sent` frame) every ending settles the id: the id the stream reported (init) becomes the stored one, so later asks resume it — after success, an error result, not-logged-in, a crash, Ctrl+C or an abandoned turn alike — and if none was reported the pending id is forgotten, so the next ask uses a fresh one. (Claude writes `<id>.jsonl` as soon as it processed a turn, even a failed one, and then refuses the id as a new `--session-id`: "Session ID … is already in use".) As a second line of defence, such an "already in use" with nothing shown rotates to a new id and retries once. `reset` / `/new` clears the stored and pending ids and drops the conversation's warm process; the plugin then warms again.
- **When ask falls back cold.** Only before the turn was sent: daemon unreachable or not starting, no `accepted` frame within 3 s (the fallback's `drop` then runs in the background, 300 ms at most), EOF or a daemon failure before `sent`. Before falling back, `ask` sends `drop` for the conversation so a stale warm process is not reused. Never: after `sent` or any event (the turn may have run: a failure is shown as a crash, exit 1), on `busy`, on `mode_change_failed` (cold would not honour the mode either), after a Ctrl+C. The exceptions after `sent` are ends where the backend said the turn did nothing: `unknown_session` (resume failed: start a new session) and "already in use" (above).
- **Protocol frames.** The daemon answers an ask with `{"accepted":true}` once the turn slot is reserved, then `{"sent":true}` immediately before writing the turn to the backend (after a verified mode change, after checking the client is still there), then events and `end`. Protocol v2 (v1 had no `sent`).
- **Environment.** Each request carries the client's environment (without `CLI_AGENT_LAST_CMD`/`CLI_AGENT_LAST_EXIT`, already in the prompt). Volatile variables (shell bookkeeping, per-terminal ids, SSH connection, terminal size, every `CLI_AGENT_*`) do not count when deciding whether a warm process matches; the denylist is in ADR 4.
- **Upgrades.** A daemon speaking another protocol version is stopped and replaced by the first ask that meets it; the replacement waits up to 3 s for the old daemon's lock. This stops every warm process, so turns running in other shells end with a lost connection.
- The daemon marks inherited file descriptors close-on-exec at start, so backends never hold the shell's pipes or ptys. Modes are passed as `--permission-mode=<mode>` and a mode starting with `-` is refused.
