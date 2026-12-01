# Milestone 1 plan — Go core + Claude backend + zsh integration

Spec: [2026-12-01-cli-agent-design.md](../specs/2026-12-01-cli-agent-design.md) (the design authority; section refs below are to it).
Goal: replace the zsh+jq prototype the user runs today with the real architecture, on Claude and zsh only.

**Rules for every task**

- **TDD.** Write the test, run it and show it failing for the right reason, write the minimum code that passes, then refactor on green.
- **Green suite.** `go test ./...` and `zsh shell/test/run.zsh` must both be green at the end of every task.
- **Commits.** One commit per task, ending with the `Co-Authored-By` trailer.

**Verify command**, used by every task and referred to below as `make check`:

```
go vet ./... && go test ./... && zsh shell/test/run.zsh
```

The Makefile defines `check`, `build` (to `./bin/cli-agent`) and `fmt`.

---

## T0 Toolchain (environment, no product code)

- **Install:** Go (latest stable) for the user only. Only Go is needed for M1; fish, pwsh and brew come in M2/M4.
- **Verify:** `go version` prints go1.2x.

## T1 Module skeleton and `version`

- **Files:** `go.mod` (`github.com/cli-agent/cli-agent`, placeholder per spec §7a-22), `cmd/cli-agent/main.go`, `internal/cli/root.go`, `internal/cli/root_test.go`, `Makefile`.
- **Behaviour:**
  - `cli-agent version` prints `cli-agent <version>`. The version is set via `-ldflags`, default `dev`.
  - An unknown command prints usage to stderr and exits 2.
- **Tests:** the root command runs with captured stdout/stderr. Check the version output and that an unknown command exits 2.
- **Decision:** use the standard library `flag` with a small subcommand dispatcher, not cobra. That keeps the binary small and start-up fast.
- **Verify:** `make check`, then `./bin/cli-agent version` prints `cli-agent dev`.

## T2 Config

- **Files:** `internal/config/config.go`, `config_test.go`, `internal/cli/config_cmd.go` and its test.
- **Behaviour:**
  - Loads TOML from `$CLI_AGENT_CONFIG`, falling back to `os.UserConfigDir()/cli-agent/config.toml`. A missing file means defaults.
  - Keys:
    - `default_backend` (default `claude`)
    - `default_mode.<backend>`
    - `allow_dangerous_modes` (default false)
    - `context.enabled` (default true), `context.max_lines` (default 50), `context.max_bytes` (default 8192)
  - `cli-agent config path`, `get K` and `set K V` (set writes the file and preserves the other keys). `edit` opens `$EDITOR`.
- **Tests:**
  - defaults when no file exists
  - a file overrides defaults
  - unknown keys are kept on `set`
  - `get` on a missing key exits 2
  - a malformed TOML error names the file and line
- **Library:** `github.com/BurntSushi/toml`.
- **Verify:** `make check`.

## T3 Conversation store

- **Files:** `internal/session/store.go`, `store_test.go`, `internal/session/lock.go` and its test, `internal/cli/session_cmd.go` and its test.
- **Behaviour:**
  - **Folder key** (spec §7a-5): the git repo root if inside one (found by walking up for `.git`, without spawning git), otherwise the physical `$PWD` with symlinks resolved. The key is `sha256(folder)` + `-` + backend.
  - Store directory: `$XDG_STATE_HOME/cli-agent/sessions/`, falling back to `~/.local/state/…`.
  - Methods: `Get`, `Put` (atomic write, mode 0600), `Delete`, `Lock(ctx, 2s)`.
  - `cli-agent session [--backend B]` prints the id or nothing. `cli-agent reset [--backend B]` deletes it and prints `✦ new conversation for <folder>`.
- **Tests:**
  - a subdirectory of the same repo gives the same key
  - a symlink to the folder gives the same key
  - different backends give different keys
  - Put/Get/Delete round-trip
  - the file mode is 0600
  - a second Lock times out after 2 s with `ErrBusy`
  - the reset and session commands
- **Verify:** `make check`.

## T4 Events and renderer

- **Files:** `internal/event/event.go`, `internal/render/render.go`, `render_test.go`.
- **Behaviour:**
  - Event kinds: `Text{s}`, `Tool{name, summary}`, `Denied{tools []string}`, `Error{msg}`, `Session{id}`, `Done`.
  - The renderer writes:
    - text verbatim, with code-fence lines dimmed
    - tools as `\n  ⚙ <name> <summary>` (dim)
    - `Denied` as `⚠ N action(s) denied in this mode (A, B) — Shift+Tab to change mode` (yellow)
    - errors as `✗ msg` (red)
    - a final newline, unless the output already ends with one
  - ANSI codes are dropped when `NO_COLOR` is set or the output is not a TTY (injected for tests).
  - Tool summaries are capped at 120 characters.
- **Tests:** golden output for each event kind in color and no-color mode, plus newline handling.
- **Verify:** `make check`.

## T5 Backend interface and Claude adapter

- **Files:** `internal/backend/backend.go` (interface and registry), `internal/backend/claude/claude.go`, `claude_test.go`, `internal/backend/claude/testdata/*.jsonl`.
- **Interface:**
  - `Name()`, `Binary()`
  - `Modes() []Mode{Name, Dangerous}` (default first)
  - `SessionStyle()`: `Preset` or `Reported`
  - `Command(req) []string`
  - `Parse(io.Reader, chan<- event.Event) error`
  - `ModeChangeOnResume() bool`
- **Claude specifics:**
  - Modes: `manual`, `acceptEdits`, `plan`, `auto`, plus dangerous `bypassPermissions`.
  - Base args: `-p --output-format stream-json --verbose --include-partial-messages --permission-mode M --permission-prompts none`.
  - New session: `--session-id <uuid>`. Resume: `--resume <id>`. The prompt goes after `--`.
- **Fixtures** are recorded from the real CLI (spec §7 rule), with the CLI version noted in `testdata/README.md`:
  - `text.jsonl`: plain reply
  - `tool_denied.jsonl`: manual mode, the model tries to write a file
  - `error.jsonl`: resume of an unknown session id

  Before committing, scrub them: replace home paths with `/home/user` and keep ids.
- **Tests:**
  - the command line for new and resumed sessions in each mode
  - the parser turns each fixture into the expected event sequence
  - unknown event types are ignored
  - a malformed line is surfaced as raw text, not a crash
- **Verify:** `make check`.

## T6 `ask`: wiring, sessions, exit codes, Ctrl+C

- **Files:** `internal/cli/ask.go`, `ask_test.go`, `internal/proc/proc_unix.go` (with a `proc_windows.go` stub returning "unsupported" until M2).
- **Behaviour:**
  - `cli-agent ask --backend B --mode M [--last-cmd S --last-exit N] -- MSG`
  - Takes the lock. Builds the command: a new session presets an id, an existing one resumes.
  - Runs the backend in its own process group with stdin set to `/dev/null`, parses and renders.
  - After success, a new session id is stored. The id is also stored if the backend already emitted it before a Ctrl+C.
  - If resume fails because the session is unknown (error fixture), it prints `previous conversation unavailable, starting a new one`, deletes the stored id and retries once as a new session.
  - An invalid mode for the backend, or a dangerous mode without `allow_dangerous_modes`, exits 2.
  - Exit codes follow spec §7a-10. On SIGINT, the process group gets SIGINT, then SIGKILL after 2 s, and `ask` exits 130.
- **Tests** use a fake `claude` built from `internal/backend/claude/testdata/fakeclaude` (a Go test binary that replays a fixture named by an env var and logs its argv):
  - first ask presets and stores the id
  - second ask resumes
  - a failed first ask stores nothing
  - unknown-session triggers exactly one retry
  - a busy lock exits 1 with `conversation busy in another shell`
  - Ctrl+C on a long-running fake kills it and exits 130
  - a backend missing from PATH exits 3 with an install hint
- **Verify:** `make check`. Then a manual smoke test in a temp dir: `./bin/cli-agent ask --backend claude --mode manual -- "remember mango"`, followed by a second ask recalling it.

## T7 Terminal context

- **Files:** `internal/termctx/termctx.go`, `redact.go`, and tests for both. Wired into `ask`.
- **Behaviour:**
  - When `context.enabled` is set:
    - inside tmux (`$TMUX` set), take `tmux capture-pane -p -S -<max_lines>`
    - otherwise, if `--last-cmd` was given, use `$ <cmd>  (exit N)`
  - Apply redaction (spec §7a-12), then cap to max_lines and max_bytes.
  - Prepend to the prompt as:

    ````
    Terminal context (recent output, may be truncated):
    ```
    …
    ```

    ````
  - Kitty, WezTerm and Ghostty sources come later. Each is an interface implementation, so adding one is local.
- **Tests:**
  - redaction table covering `FOO_TOKEN=abc`, `Authorization: Bearer x`, `sk-ant-…`, `sk-…`, `ghp_…`, `AKIA…`, and a non-secret line that must stay untouched
  - caps are applied
  - the fallback is used when not in tmux
  - disabled config sends nothing (asserted via the fake's logged argv)
- **Verify:** `make check`.

## T8 `backends` and `modes`

- **Files:** `internal/cli/list_cmd.go` and its test.
- **Behaviour:**
  - `cli-agent backends` prints one line per backend as `name<TAB>installed|missing`, with the default backend first.
  - `cli-agent modes B` prints one mode per line, the default first. The config's `default_mode.B` is respected. Dangerous modes appear only when allowed.
- **Tests:** a temp PATH with or without a `claude` file. Mode order with and without config overrides and with dangerous modes allowed.
- **Verify:** `make check`.

## T9 zsh integration

- **Files:**
  - `shell/cli-agent.zsh`
  - `cli-agent.plugin.zsh` (repo root, just sources `shell/cli-agent.zsh`)
  - `shell/test/run.zsh`: the zpty-driven tests, with a fake `cli-agent` on PATH that logs its argv
- **Behaviour** (ported from `prototype/`, plus spec §6.4, §6.5 and §7a):
  - `Ctrl+Space` toggles agent mode and shows the `PREDISPLAY` marker `✦ <backend> [<mode>] ❯ `. The list of modes is fetched once per backend by `cli-agent modes` at first use, never at load.
  - `Shift+Tab` cycles modes when agent mode is on and keeps its original action when off. `Alt+A` cycles the installed backends (only Claude exists in M1, so it's a no-op with the message `only claude installed`).
  - Enter in agent mode:
    - an empty line does nothing
    - `/new` resets the conversation
    - `/exit` leaves agent mode
    - `/agent X` switches backend
    - `/mode X` switches mode
    - `/help` prints help
    - `!cmd` runs `cmd` as a shell command
    - anything else runs `cli-agent ask … --last-cmd … --last-exit …`
  - `$?` is preserved across an agent turn.
  - Agent-mode history lives in `$XDG_STATE_HOME/cli-agent/history` (mode 0600, last 1000 lines). Up and Down in agent mode recall it, and it never enters `$HISTFILE`.
  - zsh-syntax-highlighting and autosuggestions are muted while agent mode is on.
  - Keys are bound in the emacs, viins and vicmd keymaps. Overrides via `CLI_AGENT_KEY_*`.
  - A `preexec`/`precmd` pair records the last command and its exit code.
  - **No process is spawned at source time.**
- **Tests (zpty):**
  - toggle on and off changes the marker
  - in agent mode, `hello` plus Enter makes the fake receive `ask --backend claude --mode manual … -- hello`
  - with agent mode off, `echo hi` runs normally
  - `Shift+Tab` cycles through all 4 modes, and with agent mode off it doesn't call the fake
  - `/new` calls `reset`
  - `!echo x` prints x and calls no ask
  - `$?` is unchanged after a turn (`false`, then an agent turn, then `echo $?` gives 1)
  - a sent line is absent from `fc -l` but present in the agent history file
  - works with `bindkey -v`
- **Verify:** `make check`.

## T10 Start-up budget and switch-over

- **Files:** `shell/test/startup.zsh` and README section "Install (zsh, dev)".
- **Behaviour:**
  - Measure the time to `source cli-agent.plugin.zsh`: the median of 20 runs of `zsh -f -c 'source …'` minus `zsh -f -c :` must be under 20 ms. A test fails otherwise.
  - Switch-over on the dev machine:
    - `make build` and link `bin/cli-agent` into `~/.local/bin`
    - symlink the repo as `~/.oh-my-zsh/custom/plugins/cli-agent`
    - in `~/.zshrc`, replace `claude-agent` with `cli-agent` in `plugins=(…)`, placed before `zsh-syntax-highlighting`, after backing up `~/.zshrc`
    - remove `~/.oh-my-zsh/custom/plugins/claude-agent`
    - delete `prototype/` from the repo
- **Verify:** `make check`. Then the user opens a new Ghostty tab and checks by hand: toggle, chat, `Shift+Tab`, `/new`, `!ls`, p10k intact.

---

## Deliberately left out of M1

- bash, fish, PowerShell integrations, and Windows process handling (M2)
- Codex, Gemini, Copilot, OpenCode and custom backends (M3)
- Kitty, WezTerm and Ghostty context sources (after M3)
- GoReleaser, CI workflows, package managers, `install.sh`/`install.ps1`, `cli-agent init` (M4)
- Markdown-to-ANSI rendering beyond dimming code fences (not in v1)

## Execution

- Implementers run on sonnet, one fresh subagent per task. T9 is marked **hard** and runs on opus; T5 ports the prototype's jq parser, so sonnet is enough.
- A fresh reviewer subagent reviews each task's diff against this plan.
