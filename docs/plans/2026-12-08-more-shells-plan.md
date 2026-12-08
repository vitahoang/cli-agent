# More shells (M2a) — plan

Spec: [2026-12-08-more-shells-design.md](../specs/2026-12-08-more-shells-design.md) (approved). The spec is the design authority. "§N" below refers to it, and "row N" to the table in its §5.1. The zsh plugin `shell/cli-agent.zsh` is the reference implementation for any behaviour not spelled out (spec §3 goal 1).

Three phases, one branch each, landing in order: **A bash** (`m2a-bash`), **B fish** (`m2a-fish`), **C PowerShell** (`m2a-pwsh`). Every task is test-first and ends on a green `make check`. One commit per task.

## Conventions for every task

- **TDD.** Write the test, run it and show it failing for the right reason, write the minimum code, then refactor on green.
- **Shell suites** run under the existing zsh `zpty` harness (`shell/test/pty.zsh`), driving the shell under test against `shell/test/fake-cli-agent`, which logs every call. Each new suite is `shell/test/run-<shell>.zsh` and defines its own `t_start`. `make check` runs a suite only when its shell is installed, and otherwise prints `skip: <shell> not installed`.
- **Verify:** `make check`. Its output must end with every suite passing, the new suite's test count must have gone up, and there must be no `FAIL`.
- **Never** spawn a process while the integration loads (spec §3 goal 4). Every suite has a test that loads the integration with `PATH` stripped of `cli-agent` and the fake set to log, and checks the fake's log is empty.
- **Tools** live in the session scratchpad (spec §11 item 24):
  - bash 4.4 built from the GNU tarball with `--prefix`;
  - the fish 4.x static Linux binary;
  - ble.sh's nightly tarball unpacked to `~/.local/share/blesh`.
  
  Suites accept `T_BASH`, `T_FISH` and `T_PWSH` to pick the binary, so the same suite runs against several versions.

---

## Phase A — bash (`m2a-bash`)

### A0. Tools (setup, no commit)
- Build bash 4.4.18 into `<scratchpad>/bash44`, unpack fish 4.x into `<scratchpad>/fish4`, and unpack the ble.sh nightly into `~/.local/share/blesh`.
- **Verify:** `<scratchpad>/bash44/bin/bash --version` prints 4.4. `bash --norc -i -c 'source ~/.local/share/blesh/ble.sh --noattach; echo $BLE_VERSION'` prints a version.

### A1. Spike: bash mechanics (throwaway scripts in the scratchpad, no product code)
Answer each of these with a working script, on bash 4.4, bash 5.2 and bash 5.2 + ble.sh:
1. **Marker before the input, no new prompt line** (§5.2, §11 item 22): can a `bind -x` toggle change the prompt's last line and get readline to repaint in place? Candidates:
   - a macro `"\C-@": "\C-x\C-a\C-x\C-b"`, with `\C-x\C-a` = `bind -x` setting `PS1` and `\C-x\C-b` = a redraw command;
   - `bind -x` plus `redraw-current-line` after a changed `PS1`;
   - ble.sh `ble/prompt` hooks plus `ble/textarea#invalidate`.
2. **Streaming from `bind -x`**: run `fake-cli-agent ask` from a `bind -x` function. Does output stream, does Ctrl+C reach it (and does the shell survive the child's SIGINT), and is the terminal mode correct during and after?
3. **Type-ahead flush** after the reply (§11 item 6): e.g. a `read -t 0`-drain loop, or `stty`-free reads.
4. **`!cmd` through the accept path** (§11 item 18): a `bind -x` that sets `READLINE_LINE` inside a macro ending in `accept-line`.
5. **Last command and `$?`** without breaking `bash-preexec` or `PROMPT_COMMAND` arrays.
- **Output:** a findings note, appended to this plan as "A1 findings", naming the mechanism chosen for each item.
- **Gate:** if item 1 has no in-place route that works on 4.4, 5.2 and ble.sh, **stop and ask the user** before A4 (§11 item 2).

### A1 findings (2026-12-08)

Tested in tmux on bash 4.4.18, 5.0, 5.1 and 5.2.21, and on 5.2 with ble.sh 0.4.0-devel3.

**One mechanism for every action that changes the prompt or runs something: "stash, accept empty, act in the prompt hook".**

- A key is bound to a readline macro: `"<key>": "\C-x<a>\C-x\C-m\C-x<b>"`.
  - `\C-x<a>` is a `bind -x` function that records the intent (toggle, enter, mode, backend), saves `READLINE_LINE`/`READLINE_POINT` when the line must survive, and empties the line.
  - `\C-x\C-m` is bound to plain `accept-line`. Bind it to a private sequence, because the user's `\C-m` gets rebound.
  - `\C-x<b>` is a `bind -x` function that restores the saved line. It runs inside the *next* `readline()` call: macro text left over after `accept-line` is still read.
- Accepting an empty line adds nothing to history, runs no `PS0` command, and leaves `$?` unchanged.
- The hook, our function first in `PROMPT_COMMAND`, does the work, then sets `PS1` for the new prompt.
- **Marker in place:** before the new prompt is drawn, the hook prints `\e[<rows>A\r\e[J` *straight to the tty, once*. `<rows>` is the screen rows of the prompt being left (`${PS1@P}`, with `\001…\002` stripped, counting newlines and wraps at `$COLUMNS`). This erases the old prompt, so the new one, with the marker, replaces it in place.
  - Never put that escape inside `PS1`: readline repaints the whole prompt on some redisplays, and the escape would run again.
  - The marker goes after the prompt's last line, right before the input (spec §11 item 22): `PS1="$theme_ps1$marker"`.
- **Enter:** the stash function saves the message and empties the line. After the accept, the hook runs `cli-agent ask` as an ordinary foreground command, outside readline.
  - The tty is in cooked mode, output streams, and Ctrl+C reaches `ask`, which exits 130. The prompt comes back, and `$?` is still the user's last status (restore it with `( exit $st )` before handing on).
  - The hook must not rely on code after `ask` when `ask` dies of SIGINT. Set up the next prompt's state first.
  - The sent line vanishes from the screen, because it was emptied before the accept. The hook must erase the empty marker line and reprint `<prompt last line><marker><message>` before running `ask`, so the question stays visible as in zsh.
- **Type-ahead:** after `ask` returns, drain the tty: `while IFS= read -r -s -n 1 -t 0.01 _ </dev/tty; do :; done`. A command typed during the reply was discarded (canary test).
- **`!cmd`:** the stash function replaces `READLINE_LINE` with the command minus `!`, and the macro's `accept-line` runs it for real. It enters history and sets `$?`.
- **Shell metacharacters** in a message reach `ask`'s stdin verbatim and never run (canary test).
- **ble.sh:** the readline macro route does **not** work under ble.sh, which replaces readline. Use ble.sh's API instead:
  - widgets `function ble/widget/cli-agent-<x> { …; }` bound with `ble-bind -m <keymap> -f '<key>' cli-agent-<x>`;
  - for the marker, set `PS1` and `_ble_edit_PS1`, then `ble/prompt/clear` (which invalidates the textarea). This repaints in place.
  - Enter under ble.sh still needs a mechanism for running `ask` with the terminal. Spike it at the start of A9 (candidates: `ble/widget/accept-line` with a stashed message picked up in `PROMPT_COMMAND`, or ble's `ble/util/buffer.flush` + `ble/term/leave` around the call).
- **Test environment gotcha:** a bash built without ncurses/tinfo headers falls back to bash's bundled GNU termcap. That library has no cursor-up capability, so every redisplay goes onto a new line, which looks like a bash 4.4/5.0/5.1 bug but isn't. CI's bash 4.4 must be linked against libtinfo: put a `libtinfo.so` symlink in `LDFLAGS=-L…` if there are no dev headers, and check with `ldd` that the binary uses libtinfo.
- **Gate:** passed. The in-place marker works on 4.4, 5.2 and ble.sh, so no fallback and no user sign-off are needed.
- Spike scripts: `<scratchpad>/spike/m2.bash` (toggle), `m4.bash`/`m5.bash` (Enter, drain, `!cmd`), `ble2.bash` (ble.sh). They are throwaway; the findings above are what counts.

### A2. Core: `CLI_AGENT_SHELL`, inherited exports, doctor hints
- **Files:** `internal/doctor/doctor.go` (`checkPlugin`, `Inputs`), `internal/cli/doctor_cmd.go`, `internal/doctor/doctor_test.go`, `internal/cli/doctor_cmd_test.go`, `shell/cli-agent.zsh` (exports `CLI_AGENT_SHELL=zsh` and `CLI_AGENT_SHELL_PID=$$`), `shell/test/run.zsh` (export test).
- **Behaviour** (§6.1–2, §11 items 7 and 9):
  - Doctor resolves the shell from `CLI_AGENT_SHELL` when `CLI_AGENT_SHELL_PID` equals its parent pid. Otherwise it falls back to the `$SHELL` basename, with a leading `-` and any `-preview` suffix stripped.
  - When the exports are present but inherited, the plugin check reports `not loaded in this shell (inherited from another shell)`.
  - The hint names the right file and rc file per shell (zsh, bash, fish, pwsh, unknown).
- **Tests:** table tests for shell resolution (set/unset/inherited, `-bash`, `pwsh-preview`, unknown) and for the hint text per shell. A zsh suite test checks both exports.
- **Verify:** `go test ./internal/doctor ./internal/cli` and `zsh shell/test/run.zsh` pass, then `make check`.

### A3. Core: key notation per shell; readline parser; per-shell scan cache
- **Files:** `internal/keymap/readline.go` (+ `_test.go`), `internal/keymap/chord.go` (`ParseKeys` gains a shell argument and returns skipped keys), `internal/keymap/scan.go` (cache, sig and warned names per shell: `keymap-<shell>.json`, `keymap-<shell>.sig`; zsh keeps `keymap.json`/`keymap.sig` for compatibility, or is migrated, whichever is simpler, as long as zsh's plugin reads the right sig), `internal/daemon/keyscan.go` (pass `CLI_AGENT_SHELL`), `internal/cli/doctor_cmd.go`, and their tests.
- **Behaviour** (§6.3, §11 items 5 and 8):
  - `ParseReadline` handles `\C-x`, `\M-x`, `\ex`, `\e[Z`, quoted multi-key sequences, and the `\C-@`/`\C-space` spellings.
  - An unparseable key is skipped and reported, in every shell including zsh, instead of falling back to the defaults.
  - Scans for two shells don't overwrite each other.
- **Tests:** a table test per notation, a skip-not-fail test, and a test that scans for zsh then bash and checks both caches survive.
- **Verify:** `go test ./internal/keymap ./internal/daemon ./internal/cli`, then `make check` (the zsh suite still passes: its notice reads the right sig).

### A4. Harness and loading
- **Files:** `shell/test/run-bash.zsh` (new; reuses `pty.zsh`), `shell/cli-agent.bash` (new), `cli-agent.plugin.bash` (new, root; sources `shell/cli-agent.bash`), `Makefile` (`check` runs the bash suite when bash ≥ 4.4 is found).
- **Behaviour:** rows 12, 14, 16, 17 and §11 item 10:
  - the exports;
  - re-sourcing keeps state and doesn't double hooks;
  - interactive bash < 4.4 or `--noediting` prints one stderr line and loads nothing;
  - non-interactive bash loads nothing and prints nothing;
  - no process at load.
- **Tests:** one per behaviour. The version refusal is tested by running the suite with `T_BASH=<scratchpad>/bash44` and faking `BASH_VERSINFO` in a subshell. If that's impossible, a stub `bash 4.3` path is used, noted in the test.
- **Verify:** `zsh shell/test/run-bash.zsh`, then `make check`.

### A5. Toggle and marker
- **Files:** `shell/cli-agent.bash`, `shell/test/run-bash.zsh`.
- **Behaviour** (rows 1, 2, 15, 18; §11 items 1, 3, 22):
  - the toggle turns agent mode on and off;
  - the marker appears right before the input after the prompt's last line, coloured, in place (per A1);
  - off restores the prompt exactly;
  - `CLI_AGENT_KEY_TOGGLE` and `CLI_AGENT_COLOR` overrides work;
  - the toggle works in vi insert and command maps;
  - a theme that re-sets `PS1` each prompt (simulated starship: `PROMPT_COMMAND` assigning `PS1`) keeps the marker;
  - first toggle loads backends and modes (fake logs `backends`, `modes claude`), and a missing binary shows one line.
- **Tests:** one per bullet, reading the screen through the harness's cleaned output.
- **Verify:** `zsh shell/test/run-bash.zsh`, then `make check`.

### A6. Enter sends to the agent
- **Files:** `shell/cli-agent.bash`, `shell/test/run-bash.zsh`, `test/e2e/run.zsh` (or a new `test/e2e/run-bash.zsh`, whichever keeps e2e simple).
- **Behaviour** (rows 3, 7, 10, 11, 13; §11 item 6):
  - Enter while on runs `ask --stdin --backend B --mode M` with the message on stdin, `CLI_AGENT_TAB=<pid>:<tty>`, and `CLI_AGENT_LAST_CMD`/`LAST_EXIT` only on the first ask after a command;
  - a blank line does nothing;
  - the line doesn't enter `history`;
  - `$?` after a turn equals `$?` before it;
  - Ctrl+C during a reply stops it and gives a fresh agent line;
  - keys typed during a reply are discarded;
  - shell metacharacters in the message arrive verbatim.
- **Tests:** one per bullet (the fake echoes its stdin and env). Plus an e2e smoke with `fakeclaude`: toggle, ask, reply streamed, `$?` unchanged.
- **Verify:** `zsh shell/test/run-bash.zsh` and `zsh test/e2e/run.zsh`, then `make check`.

### A7. Mode and backend keys, history, multi-line *(risky: concurrency on the shared history file)*
- **Files:** `shell/cli-agent.bash`, `shell/test/run-bash.zsh`.
- **Behaviour** (rows 4, 5, 6, 18; §11 items 3, 17):
  - Shift+Tab cycles modes and Alt+A cycles installed backends (resetting the mode); off, both keys keep their previous bindings exactly;
  - Up/Down walk agent history in the shared file format (escapes, 1000 cap, created 0600 in a 0700 dir); a zsh-written entry is readable and the other way round;
  - Ctrl+J and Alt+Enter insert a newline, and a multi-line message arrives intact;
  - the keys work in vi maps.
- **Tests:** one per bullet, plus a cross-shell history test (zsh writes, bash reads, and the other way round) and a two-shell append test showing that no entry is corrupted (loss under race is allowed, §11 item 17).
- **Verify:** `zsh shell/test/run-bash.zsh`, then `make check`.

### A8. Slash commands, `!cmd`, warm, messages
- **Files:** `shell/cli-agent.bash`, `shell/test/run-bash.zsh`.
- **Behaviour:** row 8, row 9, §11 items 16 and 18:
  - each slash command calls the fake as in zsh (`reset`, `resume`, `resume N`), and warm follows where zsh warms;
  - `/agent` and `/mode` list, switch and report errors with zsh's wording, under the line, with a fresh prompt;
  - other `/x` goes to the AI;
  - `!cmd` runs through accept (enters history, sets `$?`, becomes the last command);
  - warm runs detached and silent with no job notice; `CLI_AGENT_NO_WARM=1` stops it.
- **Tests:** one per command, plus warm-silence (no `[1]` in output, no later output).
- **Verify:** `zsh shell/test/run-bash.zsh`, then `make check`.

### A9. Coexistence and ble.sh
- **Files:** `shell/cli-agent.bash`, `shell/test/run-bash.zsh` (a ble.sh mode: `T_BLESH=1` sources ble.sh first), `Makefile`.
- **Behaviour** (§5.2 bash targets; §11 items 1, 4):
  - works with `bash-preexec` loaded before or after;
  - `PROMPT_COMMAND` as a string and as an array;
  - a starship-like theme loaded after the integration;
  - under ble.sh, rows 1–8 and 13 hold, and ble.sh auto-complete and highlighting are muted while on and restored exactly on off.
- **Tests:** the A5–A8 suite re-run with `T_BLESH=1` (only ble-relevant tests), plus the specific load-order tests.
- **Verify:** `T_BLESH=1 zsh shell/test/run-bash.zsh` and `zsh shell/test/run-bash.zsh`, then `make check`.

### A10. Environment, start-up, CI, README
- **Files:**
  - `internal/envtab/envtab.go` (+ test): bash volatile and readonly vars reviewed (`BASH_*`, `COMP_*`, `READLINE_*`, `HISTCMD`, `EPOCH*`, `SRANDOM`, `BASHPID`), added where missing;
  - `shell/test/startup.zsh`: a bash budget of ≤ 20 ms against bash without the integration;
  - `.github/workflows/ci.yml`: Linux installs ble.sh (pinned) and builds bash 4.4, then runs the bash suite on both bash versions and with ble.sh; macOS gets `brew install bash`;
  - `README.md`: bash install (plain source, oh-my-bash, bash-it), quick start, a per-shell feature table (background turns: zsh only), macOS needs Homebrew bash, Option-as-Meta for Alt+A.
- **Tests:** an envtab table test for the new vars, and the startup check.
- **Verify:** `make check` locally, then push the branch and confirm CI is green on Linux and macOS (`gh run watch`).
- **Then:** the user tries bash by hand in Ghostty (§11 item 21), and the branch lands as the user chooses.

---

## Phase B — fish (`m2a-fish`, from main after A lands)

- **B1. Spike** (scratchpad, fish 3.4 via `T_FISH` build if needed, 3.7, 4.x):
  - key notation on both sides of 4.0 (`\c@`, `-k nul`, `ctrl-space`), checked against the fish docs for each version;
  - marker via a `fish_prompt` wrapper vs `fish_mode_prompt`, with `commandline -f repaint`;
  - streaming plus Ctrl+C from a bound function;
  - type-ahead flush;
  - `!cmd` through `commandline -f execute`;
  - `fish_autosuggestion_enabled` scope.
  
  Findings are appended here.
- **B2. `ParseFish`** in `internal/keymap/fish.go` (both notations) with table tests, wired by `CLI_AGENT_SHELL=fish`.
- **B3. Harness and loading:** `shell/test/run-fish.zsh`; `conf.d/cli-agent.fish` and `functions/` (§11 item 13):
  - exports;
  - re-source safe;
  - fish < 3.4 refusal on stderr when interactive;
  - non-interactive inert;
  - no process at load.
- **B4. Toggle and marker:** rows 1, 2, 15, 18. tide- and starship-style prompts defined after the integration keep the marker (§11 item 1).
- **B5. Enter:** rows 3, 7, 10, 11, 13; type-ahead discarded; `$status` unchanged.
- **B6. Mode and backend keys, history, multi-line** *(risky: shared history file)*: rows 4–6; vi bind mode; cross-shell history.
- **B7. Slash commands, `!cmd`, warm, messages:** rows 8–9; `fish_autosuggestion_enabled` muted while on (§11 item 4).
- **B8. Environment** (`fish_pid`, `fish_killring`-like and per-tab vars), start-up ≤ 20 ms, e2e smoke, CI (Linux fish 3.4 and current 4.x; macOS brew fish), README (fisher, by hand).

Every B task follows the same file, test and verify pattern as its A counterpart: the suite `zsh shell/test/run-fish.zsh` (with `T_FISH=<path>` for each version), then `make check`.

## Phase C — PowerShell (`m2a-pwsh`, from main after B lands)

- **C1. Spike:**
  - how `Ctrl+Space` arrives in PSReadLine on Linux/macOS terminals (`Ctrl+Spacebar` vs `Ctrl+@`);
  - running a native command from a key handler with the console as its terminal (streaming, Ctrl+C, the shell surviving);
  - `InvokePrompt` redraw with the marker before the input on oh-my-posh and starship two-line prompts;
  - `AddToHistoryHandler` chaining;
  - `!cmd` via `Insert` + `AcceptLine`;
  - type-ahead flush.
  
  Findings are appended here.
- **C2. `ParsePSReadLine`** in `internal/keymap/psreadline.go` with table tests, wired by `CLI_AGENT_SHELL=pwsh`.
- **C3. Harness and loading:** `shell/test/run-pwsh.zsh`; `shell/CliAgent.psm1` + `shell/CliAgent.psd1`:
  - exports;
  - global-scope state that survives `Import-Module -Force` (§11 item 12);
  - refusals on stderr when interactive: pwsh < 7.2, PSReadLine < 2.1 or missing, Windows (§4);
  - non-interactive inert;
  - `Remove-Module` restores everything.
- **C4. Toggle and marker:** rows 1, 2, 15, 18; vi edit mode; oh-my-posh- or starship-style `prompt` redefined after import keeps the marker.
- **C5. Enter:** rows 3, 7, 10, 11, 13; line kept out of PSReadLine history; `CLI_AGENT_LAST_EXIT` rule (§11 item 15); `$?`/`$LASTEXITCODE` unchanged.
- **C6. Mode and backend keys, history, multi-line** *(risky: shared history file)*: rows 4–6; previous PSReadLine handlers restored exactly.
- **C7. Slash commands, `!cmd`, warm, messages:** rows 8–9; `PredictionSource` muted while on (§11 item 4).
- **C8. Environment** (pwsh per-session vars), start-up ≤ 50 ms over a no-module profile (§11 item 19), e2e smoke, CI (Linux and macOS pwsh; Windows job asserts the refusal line), README (`$PROFILE`, the `Ctrl+Space` vs MenuComplete note, override example).

## Deliberately left out

- Background turns, the status line and the exit/`^D` guard for any new shell (spec §4).
- Windows support beyond the refusal line (M2b).
- `cli-agent init <shell>`, the PowerShell Gallery, and packaging (M4).
- Muting fish's built-in syntax highlighting (§11 item 4).
- Tests for oh-my-bash and bash-it beyond plain `source` (§11 item 14).
- Detecting keys the user bound in their own rc file (§11 item 3).

## Build mode

There are more than five tasks per phase, so each task (A2 onwards) goes to a fresh implementer subagent (sonnet) with that task's section, the spec, and the conventions above. A2 and A3 both touch `internal/cli/doctor_cmd.go`, so they run one after the other. A4–A10 run in order. A0 and A1 are done in the main session, because A1 ends at a user gate. Risky tasks (A7, B6, C6) get a review as soon as they're built. The whole branch gets one review at the end of each phase.
