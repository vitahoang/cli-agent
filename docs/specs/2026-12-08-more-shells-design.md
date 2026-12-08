# More shells (milestone 2a): bash, fish, PowerShell — design

Status: approved. Date: 2026-12-08.
Tags: **[user]** = decided by the user; **[mine]** = my call, open to change; **[builder]** = left to whoever builds it.

Related: [main design spec](2026-12-01-cli-agent-design.md) (§2 goals 8 and 10, §7a items 19–20, §8 file layout), [ADR 7](../adr/0007-shells-core-set-first.md), [glossary](../GLOSSARY.md) (*core set*, *shell integration*, *marker*).

## 1. Intent

cli-agent works only in zsh today. Milestone 2 brings it to bash, fish and PowerShell 7, the other shells the main spec promises (goal 8) **[user]**. The audience is **public users** **[user]**: people who install it from the README with no help from us. So a first run that just works matters as much as the features: a clear refusal on an unsupported shell version, no clash with popular prompt themes and frameworks, and a working doctor.

## 2. Scope

M2 is split ([ADR 7](../adr/0007-shells-core-set-first.md)) **[user]**:

- **This spec (M2a):** bash, fish and PowerShell on **Linux and macOS**.
- **Later (M2b, own spec):** PowerShell on Windows: `LockFileEx` for the conversation lock, job objects for the process tree, and a named-pipe daemon.

Each shell lands on its own branch, in the order **bash → fish → PowerShell** **[user]**.

## 3. Goals

1. **The core set in every new shell** **[user]**, behaving as zsh does today (§5). The zsh plugin is the reference: where this spec is silent, do what `shell/cli-agent.zsh` does, minus background turns.
2. **Supported versions** (main spec §7a item 19): bash ≥ 4.4, fish ≥ 3.4 (including fish 4.x), PowerShell ≥ 7.2.
3. **ble.sh is an enhancement** **[user]**. Plain bash with readline must work fully, and with ble.sh loaded nothing may break.
4. **Loading spawns no process**, and sourcing adds at most 20 ms to shell start-up (main spec §5), measured like zsh's `shell/test/startup.zsh`.
5. **Doctor knows the shell.** `cli-agent doctor` gives the right install hint and checks key conflicts for whichever shell runs it (§6).
6. **Install routes** (main spec §2 goal 10; packaging itself is M4):
   - bash: oh-my-bash, bash-it, plain `source`;
   - fish: fisher, plus copying the files by hand;
   - PowerShell: `Import-Module <repo>/shell/CliAgent.psd1` from `$PROFILE`. The Gallery is M4.
7. **README:** install and quick start for each shell, a per-shell feature table (background turns: zsh only), and known key collisions (PSReadLine `Ctrl+Space` = MenuComplete; `Alt+A` on macOS needs Option-as-Meta).

## 4. Non-goals and anti-goals

**Non-goals**
- **Background turns, the status line and the exit/`^D` guard** for the new shells **[user]**. These come in a later spec. In the new shells a reply streams in the foreground, as zsh did before ADR 6.
- **Windows** (M2b) **[user]**. On Windows the PowerShell module prints one line, `cli-agent: PowerShell on Windows is not supported yet`, and loads nothing else **[mine]**: concurrent asks there are not locked yet.
- **`cli-agent init <shell>`** (the `eval` route). Packaging is M4 **[mine]**.
- Windows PowerShell 5.1, `cmd.exe`, nushell (main spec §3).

**Anti-goals** (main spec §4, restated because they decide edge cases)
- Never run a typed line as a shell command while agent mode is on, or send it to an AI while agent mode is off. Keys typed while a reply streams must not run as shell commands afterwards.
- Never break the user's prompt theme or other plugins.
- No business logic in a shell integration: it handles keys, the marker and Enter, and calls `cli-agent`.

## 5. The core set, per shell

### 5.1 Behaviour (all shells)

| # | Behaviour | Notes |
|---|---|---|
| 1 | **Toggle** (`Ctrl+Space` by default) turns agent mode on or off. Off by default in every new shell. | Binding a key that is already bound must restore the old binding exactly on off. |
| 2 | **Marker** `✦ <backend> [<mode>] ❯ ` before the input while on, coloured with `CLI_AGENT_COLOR` (a 256-colour index, default 208, bold). | It appears and disappears without a new prompt line where the shell allows it (§5.2). |
| 3 | **Enter** while on sends the line to `cli-agent ask --stdin --backend B --mode M`, with the message on stdin. An empty or blank line does nothing. | Other keys that accept a line (e.g. PSReadLine `AcceptAndGetNext`) behave like Enter while on. |
| 4 | **Shift+Tab** cycles the backend's modes (`cli-agent modes B`); **Alt+A** cycles installed backends (`cli-agent backends`). Off: the keys keep their usual meaning. | Both lists load lazily on first toggle and are cached for the shell's life. Switching backend resets to its first (default) mode. |
| 5 | **Up / Down** walk agent-mode history while on. | Shared file `$XDG_STATE_HOME/cli-agent/history` (default `~/.local/state/cli-agent/history`), same format as zsh: one entry per line, `\` and newline escaped as `\\` and `\n`, the last 1000 kept. Lines sent to the AI never enter the shell's own history. |
| 6 | **Ctrl+J and Alt+Enter** insert a newline while on (a multi-line message). | |
| 7 | **Ctrl+C** while a reply streams stops it: `ask` handles SIGINT and exits 130. On the input line it clears the line, as the shell does. | The integration must survive `ask` dying of SIGINT and still redraw a fresh agent-mode line. |
| 8 | **Slash commands:** `/new` (`cli-agent reset --backend B`, then warm), `/resume` (`cli-agent resume --backend B`), `/resume N` (then warm), `/exit`, `/help`, `/agent [name]`, `/mode [name]`. Any other `/x` goes to the AI unchanged. **`!cmd`** runs `cmd` as a shell command and stays in agent mode. | Messages and errors as in zsh (`_cli_agent_slash_agent`, `_cli_agent_slash_mode`, `_cli_agent_help`), shown the shell's way (§5.2). |
| 9 | **Pre-warm:** `cli-agent warm --backend B --mode M` in the background, fully detached and silent, on toggle-on, backend switch, `/new` and `/resume N`. `CLI_AGENT_NO_WARM=1` disables it. | No job-control noise (`[1] 12345`), and nothing printed later. |
| 10 | **Terminal context:** the last command line and its exit status, passed as `CLI_AGENT_LAST_CMD` / `CLI_AGENT_LAST_EXIT` on the first ask after a command ran, as zsh does (`_cli_agent_ran`). | |
| 11 | **Per-tab environment:** every `ask` gets `CLI_AGENT_TAB=<shell pid>:<tty path>` (`plainTabID` in `internal/cli/tabenv.go`). | The tty may be looked up with one `tty` call on first toggle and cached (the "no spawn" rule is only for loading) **[mine]**. If unknown, `<pid>:` is valid. |
| 12 | **Exports at load, without a process:** `CLI_AGENT_PLUGIN_VERSION=1`, `CLI_AGENT_SHELL=bash\|fish\|pwsh` (new, §6), and `CLI_AGENT_KEYS="toggle=… mode=… backend=… newline=…"` in the shell's own key notation. | zsh also starts exporting `CLI_AGENT_SHELL=zsh` **[mine]**. The plugin protocol stays 1: nothing in the binary/plugin contract changes. |
| 13 | **`$?` is untouched.** An agent turn never shows up as the last command's status in the prompt, `$?`, `$status` or `$LASTEXITCODE`. | |
| 14 | **Re-sourcing keeps state** (agent mode included) and never doubles a hook or binding. | |
| 15 | **Key overrides:** `CLI_AGENT_KEY_TOGGLE`, `CLI_AGENT_KEY_MODE`, `CLI_AGENT_KEY_BACKEND`, read at load, in the shell's own notation (main spec §7a item 2). | |
| 16 | **The binary:** `$CLI_AGENT_BIN`, else the repo's `bin/cli-agent` (dev), else `cli-agent` on `PATH`, as in zsh. A missing binary gives one clear line on first toggle, not at load. | |
| 17 | **Unsupported version:** the integration prints one line (e.g. `cli-agent: needs bash ≥ 4.4 (this is 3.2; on macOS: brew install bash)`), defines nothing, and returns success, so the user's rc file keeps going. | |
| 18 | **Vi modes:** keys are bound in insert and command keymaps where the shell has them (bash `set -o vi`, fish `fish_vi_key_bindings`, PSReadLine `-EditMode Vi`). Enter in command mode sends the line too. | |
| 19 | **Ghostty and others' shell integration:** when the terminal tracks command boundaries (OSC 133), an agent turn reports as a command in the same way zsh's `_cli_agent_semantic` does. | **[builder]**: only where the shell's integration can be detected without a process. |

### 5.2 How each shell does it

These are the expected mechanisms. The builder may pick another one that meets §5.1, but must say why in the plan.

**bash**
- **Keys:** `bind -x` functions using `READLINE_LINE` / `READLINE_POINT`. Saved with `bind -p`/`bind -X` and restored on off.
- **Marker:** a prefix on `PS1`. Readline does not repaint the prompt when a `bind -x` function changes `PS1`, so the plain-readline route needs a redraw trick (for example, the toggle key bound to a macro that calls the `bind -x` function and then a redraw command). **Risk: needs a spike first** (§9). The fallback, if no trick is reliable, is to redraw the prompt on a new line. Under ble.sh, use its prompt and redraw hooks.
- **Last command:** a `DEBUG` trap and `PROMPT_COMMAND`, or `bash-preexec` / ble.sh hooks when present, chained and never replacing the user's own.
- **Coexistence targets:** starship, oh-my-bash themes, bash-it, `bash-preexec`, ble.sh (with its auto-complete and syntax highlighting), `set -o vi`, and `PROMPT_COMMAND` as a string or an array (bash 5.1+).

**fish**
- **Keys:** `bind` functions with `commandline` to read or replace the line. Saved and restored on off, in every bind mode in use.
- **Marker:** wrap `fish_prompt` (or use `fish_mode_prompt`) and `commandline -f repaint`.
- **Last command:** `fish_preexec` / `fish_postexec` events.
- **Key notation:** fish 4.0 changed it (`ctrl-space` vs `\c@` / `-k nul`). The integration must work on 3.4–3.7 and 4.x, so check the docs for each version range; don't assume.
- **Messages** (`/help`, errors): printed under the line, then repaint.
- **Coexistence targets:** tide, starship, `fish_vi_key_bindings`, fisher-installed plugins, autosuggestions.
- **Layout for fisher:** `conf.d/cli-agent.fish` at the repo root loads `shell/cli-agent.fish` (main spec file layout).

**PowerShell**
- **Keys:** `Set-PSReadLineKeyHandler` script blocks. The previous handlers are saved with `Get-PSReadLineKeyHandler` and restored on off.
- **Marker:** wrap the `prompt` function and redraw with `[Microsoft.PowerShell.PSConsoleReadLine]::InvokePrompt()`.
- **Enter:** read the buffer with `GetBufferState`, clear it, run `ask` with the console as its terminal, then a fresh prompt. The line must not enter PSReadLine history; use `AddToHistoryHandler`, chained with any existing one. Never execute it as PowerShell.
- **Last command:** `Get-History -Count 1` plus `$?` / `$LASTEXITCODE`, captured at the top of the wrapped prompt.
- **Module:** `shell/CliAgent.psm1` with a manifest `shell/CliAgent.psd1`. A `Remove-Module` restores the keys and the prompt.
- **Coexistence targets:** oh-my-posh, starship, PSReadLine predictions (`PredictionSource`), PSReadLine vi mode.

## 6. Core (Go) changes

1. **`CLI_AGENT_SHELL`** is read by doctor and the key scan. When it is unset, fall back to the basename of `$SHELL` **[mine]**.
2. **Doctor's plugin check** (`internal/doctor/doctor.go` `checkPlugin`): the hint names the right file and rc file for the shell (`~/.bashrc`, `~/.config/fish/config.fish` / fisher, `$PROFILE`). "Restart the shell" names the shell (`exec bash`, `exec fish`, restart pwsh).
3. **Key notation:** parsers for readline (`\C-@`, `\e[Z`, `\ea`, `"\C-x\C-a"`), fish (both notations, §5.2) and PSReadLine chords (`Ctrl+Spacebar`, `Shift+Tab`, `Alt+a`), next to `keymap.ParseZsh`. They are pure functions with table tests, chosen by `CLI_AGENT_SHELL` wherever `CLI_AGENT_KEYS` is parsed today. A key a parser does not understand is skipped with a doctor note, never a failure.
4. **Per-tab environment:** nothing changes in the core (the core captures `ask`'s own environment). The doctor's Bash-allow-rule warning (`checkTabEnv`) is shell-independent and stays as is. Port only the exports (§5.1 rows 11–12), as the main-session spec §14 asked.
5. **Environment denylist** (`internal/envtab/envtab.go`, ADR 4): add the new shells' volatile and readonly variables, so they neither make a warm process look stale nor fail an `unset`. bash already appears in the comment; fish (`fish_pid`, `status`-like, `COLUMNS`/`LINES`, `SHLVL`) and pwsh (`PSModulePath`-like per-session values) need review **[builder]**: list what changes per tab and what is readonly.

## 7. Testing

- **PTY tests per shell,** reusing the zsh `zpty` harness (`shell/test/pty.zsh`) to drive `bash --norc -i`, `fish --no-config -i` and `pwsh -NoProfile -NoLogo` against `shell/test/fake-cli-agent` **[mine]**. That is one harness with no new Go dependency. The main spec allowed Go PTY tests for bash; this choice supersedes that. Each suite covers every row of §5.1 it can observe.
- **ble.sh** gets its own bash suite run (ble.sh loaded) for rows 1–8 and 13.
- **Start-up budget** per shell, added to `shell/test/startup.zsh` (or a sibling): hyperfine-style, 10 warm runs, compared with the integration absent, ≤ 20 ms (CI uses `CLI_AGENT_STARTUP_BUDGET_MS`).
- **e2e** with `test/e2e/fakeclaude`: one smoke per shell (toggle, ask, reply streamed, `$?` unchanged).
- **CI:**
  - Linux: install fish 3.x and 4.x (one each), PowerShell and ble.sh.
  - macOS: Homebrew bash and fish; PowerShell from the runner image or brew.
  - `make check` runs every suite whose shell is installed, and skips the others with a visible notice (locally).
- **Real shells available here:** bash 5.2, fish 3.7, pwsh 7.7. ble.sh is not installed.

## 8. Deliverables per shell branch

1. `shell/cli-agent.<bash|fish>` or `shell/CliAgent.psm1` (+ `.psd1`), plus the plugin-manager entry files (`cli-agent.plugin.bash`; `conf.d/cli-agent.fish`).
2. The core changes of §6 needed for that shell (key parser, doctor hint, denylist).
3. Its PTY suite, its start-up check, its e2e smoke and its CI job.
4. README: install, quick start and known collisions for that shell, and its row in the feature table.

## 9. Risks and open questions for the builder

- **bash marker redraw** (§5.2) is the main unknown. Spike it first on bash 4.4 and 5.2, plain readline and ble.sh. If the only reliable route is a prompt on a new line, say so in the plan before building the rest.
- **PSReadLine `Ctrl+Spacebar`** may not reach PowerShell in some terminals on Linux/macOS (it often arrives as `Ctrl+@`/NUL). The builder checks how PSReadLine names it there and documents the override.
- **Streaming from inside a key handler:** `ask` must own the terminal (raw-mode restored, cooked output, Ctrl+C delivered) while a `bind -x` function, fish binding or PSReadLine handler runs it. Confirm this per shell early.

## 10. Left for later

- Background turns, the status line and the exit guard for bash, fish and PowerShell.
- M2b (Windows).
- `cli-agent init <shell>` and packaging (M4).

## 11. Settled after the builder check

A fresh reader's questions, answered here. Where an item below and an earlier section disagree, this section wins.

**Prompt and marker**
1. **Theme load order.** The integration survives any load order **[mine]**. Public users won't read a "load after your theme" note. Like zsh's `_cli_agent_hook_check`, it re-asserts its prompt wrapper and bindings at each prompt when a theme has replaced them (starship re-setting `PS1` in `PROMPT_COMMAND`, oh-my-posh or starship redefining `prompt`, tide defining `fish_prompt`).
2. **Bash fallback sign-off.** If the spike shows that only a new-line prompt redraw works, the user approves it before the rest of bash is built **[mine]**.

**Keys**
3. **The toggle stays bound** while agent mode is off, as in zsh. The other keys are bound only while on, and their previous bindings are restored exactly. "On a collision the user's variable wins" (main spec §7a item 2) means `CLI_AGENT_KEY_*` beats our default. We do not detect keys the user bound in their rc file **[mine]**.
4. **Muting** (main spec §6.4) **[mine]**, while agent mode is on:
   - suggestions and predictions are switched off where the shell has a per-session switch: ble.sh auto-complete, fish autosuggestions (`fish_autosuggestion_enabled`, fish ≥ 3.4), and PSReadLine `PredictionSource`;
   - syntax highlighting is switched off where that is session-local (ble.sh). fish's built-in highlighting is left alone, because changing `fish_color_*` touches universal variables.
   Everything is restored exactly on off.
5. **Key-conflict scan per shell** **[mine]**. `keymap.json`, its signature and the "last warned" state are kept per `CLI_AGENT_SHELL` (e.g. `keymap-bash.json`), so two shells don't invalidate each other's cache or notices. The toggle-on notice (zsh `_cli_agent_keys_notice`) is ported. The scan stays about the terminal and the OS, as `Scan` does today. Collisions inside the shell (PSReadLine, readline defaults, macOS Option not sending Meta) are README notes, not checks.
6. **Keys pressed while a reply streams are thrown away** when the reply ends **[mine]**, as in the background-turn spec §4. Nothing typed ahead runs as a shell command or reaches the AI. The toggle key does nothing during a reply in the new shells.

**Doctor**
7. **Inherited exports.** Each integration also exports `CLI_AGENT_SHELL_PID` (its shell's pid, a plain parameter, no process) **[mine]**. Doctor counts the plugin as loaded in this shell only when that pid is doctor's parent process, else it reports "not loaded in this shell (inherited from another shell)". When `CLI_AGENT_SHELL` is unset or inherited, doctor falls back to the basename of `$SHELL`, with a leading `-` and any `-preview` suffix stripped. Unknown names give the generic hint.
8. **An unparseable key is skipped with a doctor note**, in every shell including zsh. Today one bad key makes `Scan` fall back to the zsh defaults **[mine]**.
9. **`CLI_AGENT_SHELL=zsh` lands on the bash branch**, with the per-shell parsers' shared plumbing **[mine]**.

**Loading and environments**
10. **Non-interactive shells and missing line editors** **[mine]**.
    - In a non-interactive shell the integration exports nothing and prints nothing (scp, rsync, `fish -c`, `pwsh -Command`).
    - In an interactive shell with no line editor (bash `--noediting`; pwsh without PSReadLine) it prints one line to stderr and loads nothing.
    - The version refusal and the Windows refusal (§4) also go to stderr, and only in interactive shells.
11. **PSReadLine ≥ 2.1** (the version bundled with pwsh 7.2) **[mine]**. Below that, the same one-line refusal applies. The builder checks each API used against the 2.1 docs.
12. **pwsh state** lives in global scope (`$global:` variables), so it survives `. $PROFILE` and `Import-Module -Force` **[mine]**. `Remove-Module` turns agent mode off and restores keys and prompt.
13. **fisher layout.** The fish integration lives in `conf.d/cli-agent.fish` plus `functions/*.fish` at the repo root. `shell/` holds no copy **[mine]**. Without the repo, the binary comes from `CLI_AGENT_BIN` or `PATH` only. Installing by hand means copying those two folders into `~/.config/fish/`.
14. **oh-my-bash and bash-it:** one root `cli-agent.plugin.bash` that sources `shell/cli-agent.bash`, plus README steps for each. Only plain `source` is tested **[mine]**.

**Behaviour**
15. **pwsh `CLI_AGENT_LAST_EXIT`** **[mine]**: `0` when `$?` is true. When it is false: `$LASTEXITCODE` if the last command was a native program and that is non-zero, else `1`.
16. **Messages** (`/help`, `/mode` listings, errors) print under the input line, followed by a fresh prompt, in every shell **[mine]**.
17. **History file:** append with one write per entry, and trim to 1000 by temp file and rename, as zsh does. Losing an entry to a race between two shells is accepted **[mine]**.
18. **`!cmd`** goes through the shell's own accept path, as in zsh, where the shell allows it **[mine]**. It enters shell history, becomes the last command, and sets `$?`. A shell that can't do this from a key handler gets the closest equivalent, named in the plan.

**Performance and testing**
19. **Start-up budget** **[mine]**: ≤ 20 ms for bash and fish. For pwsh, ≤ 50 ms over a profile without the module, because module import has a fixed cost. Same measuring method as zsh.
20. **CI versions** **[mine]**:
    - Linux: bash 4.4 (built or containerised) and the current bash; fish 3.4 and the current 4.x; current pwsh; a pinned ble.sh release.
    - macOS: current Homebrew bash, fish and pwsh.
21. **Done on macOS** means green macOS CI **[mine]**. On Linux, the user tries each shell by hand in Ghostty before the branch lands (main spec §7a item 21).

**Decided by the user after the builder check** (2026-12-08, accepting the recommendations)
22. **Marker position:** right before the input in every shell, after the theme's last prompt line, keeping the theme's prompt, as zsh does **[user]**. In bash this means splitting `PS1` at its last line (and handling themes that set it every prompt, item 1).
23. **PowerShell toggle:** `Ctrl+Space`, the same as every shell, even though it hides PSReadLine's MenuComplete while the module is loaded. The README shows how to move it with `CLI_AGENT_KEY_TOGGLE` **[user]**.
24. **Tools for the spikes:** ble.sh is installed user-level in `~/.local/share/blesh`. fish 4.x and bash 4.4 are tested in throwaway containers, not installed on the system **[user]**. This machine has no docker or podman, so they are built or unpacked into a throwaway user-level folder instead, never system-wide **[mine]**. CI covers them too (item 20).
