# Background turns — plan

Spec: [2026-12-07-background-turn-design.md](../specs/2026-12-07-background-turn-design.md) (approved). Every task is test-first and lands on a green `make check`. Commits use the noreply author with the Co-Authored-By trailer.

## Mechanism (recorded in ADR 0006 by T1)

The turn runs as a **detached `cli-agent ask` process**, and the foreground shows it through a small **`cli-agent attach`** process. The spec (§6) leaves the choice to the builder. Detaching from a process that is already the foreground job of a zle widget is fragile. Keeping the turn detached from the start makes "go to the background" just "stop attaching".

**Per-tab turn folder:** `<runtime dir>/turns/<tab id>/`, dir 0700, files 0600. Tab id is the sanitised `<shell pid>-<tty>`, as in envtab. It holds:
- `out`: the rendered output, byte-exact, capped at 10 MB with a drop marker;
- `status.json`: written atomically by the turn process. It records `pid`, `state` (`waiting|running|ended`), `started`, `step`, `exit` and `detached`;
- `seen`: the byte offset the user has seen.

## Tasks

### T1 — ask can render to a file and keep a status file (core) [risky: concurrency]
- **Files:**
  - `internal/cli/ask.go`, `ask_warm.go`;
  - `internal/render/render.go`, a step-name helper shared with the in-stream status;
  - new `internal/turnfile/` (folder, atomic status, capped output writer);
  - `docs/adr/0006-background-turn.md`.
- **Behaviour:**
  - hidden flags `--turn-dir D --width N --color on|off`;
  - output goes to `D/out` with no transient spinner frames;
  - `status.json` follows the turn: waiting (lock or daemon queue) → running (with step: thinking / `<Tool>: <arg>` / writing reply) → ended (exit code);
  - the 10 MB cap keeps the newest bytes, and a later replay starts with `… earlier output dropped`;
  - not built on Windows.
- **Tests (Go):**
  - step names match the renderer's;
  - status moves through its states with a fake backend;
  - files are created 0600 in a 0700 folder;
  - the cap and its marker;
  - output in a file has no `\r\e[2K` frames.
- **Verify:** `go test ./internal/turnfile ./internal/render ./internal/cli`.

### T2 — the turn process stops with its tab and notifies (core) [risky: process lifecycle]
- **Files:** `internal/cli/ask.go`, `internal/turnfile/`, `internal/config` (`render.notify = auto|on|off`).
- **Behaviour:**
  - `--parent PID --tty PATH`: when the parent shell is gone (polled about every 1 s), the turn is interrupted, as on Ctrl+C, then the `out` file is deleted;
  - SIGHUP and SIGTERM do the same;
  - on end, when `detached` is set and notify allows it, OSC 9 `cli-agent: reply ready` / `agent stopped` is written to `--tty`;
  - `auto` means only on a known terminal (the env markers the plugin's OSC 133 check uses).
- **Tests:**
  - the parent dies → interrupt reaches the fake backend within 3 s;
  - notify on/off/auto × detached/not;
  - text for success and for error.
- **Verify:** `go test ./internal/cli ./internal/config`.

### T3 — `cli-agent attach` (core) [risky: tty and signals]
- **Files:** new `internal/cli/attach_cmd.go` (unix only) and tests using a pty (`golang.org/x/sys/unix`, already a dependency).
- **Behaviour:**
  - replays `out` from `seen`, wrapped in OSC 133 C…D when told to;
  - follows the file until `state=ended`;
  - reads the tty raw;
  - the toggle bytes (`--key`, default `^@`) set `detached=true`, save `seen` and exit 10;
  - Ctrl+C sends SIGINT to the turn pid (the second press leads to abandon through the ask's own logic);
  - Ctrl+Z behaves as today (stop, so the widget runs nothing);
  - other bytes are discarded;
  - on end it prints the rest, saves `seen`, clears the folder and exits with the turn's exit code;
  - the tty mode is always restored.
- **Tests:**
  - replay from an offset;
  - follow until end;
  - the toggle exits 10 with `seen` saved;
  - Ctrl+C reaches the turn pid;
  - typed bytes are not passed on;
  - the tty is restored after a panic or a signal.
- **Verify:** `go test ./internal/cli -run Attach`.

### T4 — plugin: run through attach, background and ready states (shell)
- **Files:** `shell/cli-agent.zsh`, `shell/test/run.zsh`, `shell/test/fake-cli-agent` (it learns the `--turn-dir` / `attach` protocol).
- **Behaviour (spec §4.1, §7 1–8, 15, 18, §8):**
  - an agent question starts `ask --turn-dir …` disowned, then `attach`;
  - exit 10 → background: agent mode off and an empty shell prompt;
  - in background or ready state, the toggle widget attaches or replays, keeps half-typed input, and lands in agent mode when the turn has ended;
  - re-sourcing the plugin or `exec zsh` picks the turn up again;
  - `exit` or Ctrl+D warns once, then stops the turn;
  - `zshexit` stops the turn;
  - `$?`, OSC 133 and the last-command bookkeeping follow §7.15;
  - the foreground behaviour is unchanged when the binary has no `attach` (Windows, old binary).
- **Tests (zpty):**
  - Ctrl+Space while streaming gives a shell prompt, and shell commands run;
  - Ctrl+Space resumes and shows the missed output;
  - a ready reply prints before agent mode;
  - half-typed input is kept;
  - the exit warning;
  - Ctrl+C while watching;
  - the existing `ctrl_z_*` tests stay green.
- **Verify:** `zsh shell/test/run.zsh`.

### T5 — plugin: the status line (shell)
- **Files:** `shell/cli-agent.zsh`, `internal/cli` (a hidden `status-feed` that prints a line about every 200 ms from `status.json` and exits when the turn ends), tests.
- **Behaviour:**
  - while a background turn exists, a `zle -F` handler reads the feed and draws the dim line under the buffer through `POSTDISPLAY` + `region_highlight`;
  - the line reads `⠼ agent · m:ss · step`, then `✓ reply ready · Ctrl+Space` / `✗ agent stopped · Ctrl+Space`;
  - completion lists and other plugins' `zle -M` messages win;
  - nothing runs when no turn exists;
  - no cost at source time.
- **Tests:**
  - zpty: the line appears and updates, turns to ready, goes away after a replay, survives a multi-line buffer, and keeps the marker and syntax highlighting intact;
  - `startup.zsh`: the budget still holds.
- **Verify:** `make check`.

### T6 — end to end, docs
- **Files:**
  - `test/e2e/run.zsh` and `test/e2e/fakeclaude` (tool-call events for step names);
  - `README.md`;
  - `docs/GLOSSARY.md` if terms change.
- **Tests (e2e, real binary + daemon):**
  - background → shell command → ready → replay is byte-exact;
  - the status line shows `Bash: …` from a fake tool call;
  - a second tab's turn shows `waiting for another tab` and can be backgrounded;
  - closing the tab (killing the pty) stops the turn, and the fake sees the interrupt;
  - the OSC 9 notification appears in the pty output only when detached.
- **Verify:** `make check` is green locally, and CI on ubuntu and windows (macOS as before).

## Left out

- Background turns for bash, fish and PowerShell.
- Several turns per tab.
- Turns that outlive their tab.
- Interactive permission prompts.
- The two known macOS zsh-test failures (`history_kept_apart`, `last_command_passed_once`). They are tracked separately and are not caused by this work.
