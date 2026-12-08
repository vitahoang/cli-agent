# Glossary

- **Agent mode** — a shell state toggled by a key (default `Ctrl+Space`). While on, pressing Enter sends the typed line to the active backend instead of running it as a shell command. Off by default in every new shell.
- **Backend** — an AI coding CLI that `cli-agent` drives in headless mode (Claude Code, Codex CLI, Gemini CLI, GitHub Copilot CLI, OpenCode, or a user-defined *custom* backend). Each backend logs in with its own vendor CLI; `cli-agent` never stores API keys.
- **Permission mode** — the backend's *own* approval/sandbox setting, under its *native* name (e.g. Claude's `manual`, `acceptEdits`, `plan`, `auto`). Not unified across backends. `Shift+Tab` cycles the modes the active backend actually supports.
- **Conversation** — one backend session. By default it is the backend's *main session*; with `session.scope = "folder"` it is scoped to a (folder, backend) pair. Follow-up messages resume it; `/new` starts a new one; `/resume` goes back to a recent one.
- **Main session** — the default conversation: one per backend, shared by every shell and folder, with the backend running in `$HOME`. Each message says which folder (and git repo/branch) the shell is in. See [ADR 5](adr/0005-main-session.md).
- **Location line** — the first line of every message: `Shell location: <folder> (git repo <root>, branch <b>).`, read from `.git/HEAD` without running git. In main scope it adds that the backend's tools run in `$HOME`.
- **Setup check** — `cli-agent doctor`: ordered PASS/FAIL checks of the install, daemon, logins and key conflicts, in tiers (offline, `--login`, `--full`).
- **Key conflict** — one of cli-agent's keys (e.g. `Ctrl+Space`) that the terminal or OS takes before the shell sees it.
- **Cold cache** — a turn where the provider built its prompt cache instead of reading it, which makes the reply slower and costlier.
- **Shell integration** — the thin per-shell layer (zsh, bash, fish, PowerShell) that owns keybinds, the prompt marker and Enter handling, and calls the `cli-agent` core binary.
- **Core set** — what every shell integration provides: agent-mode toggle and marker, Enter routing, mode and backend keys, agent-mode history, multi-line input, slash commands and `!cmd`, pre-warming, per-tab environment, the doctor exports, and an unchanged `$?`. Background turns and the status line are outside it for now (zsh only; [ADR 7](adr/0007-shells-core-set-first.md)).
- **Core** — the single Go binary `cli-agent`: config, backend adapters, conversations, terminal context, output rendering.
- **Marker** — the indicator shown before the input while agent mode is on, e.g. `✦ claude [manual] ❯`.
- **Terminal context** — recent output (~50 lines) or, failing that, the last command and its exit code, sent along with a message so "fix this" works.
- **Background turn** — a turn sent away from the foreground with `Ctrl+Space` while its reply streams: the agent keeps working, the tab gets a shell prompt back, and a status line under the input shows what the agent is doing. It belongs to its tab and stops when the tab closes.
- **Watching** — a turn streaming in the foreground (input blocked, as before background turns existed). `Ctrl+Space` sends it to the background; `Ctrl+C` stops it.
- **Status line** — the dim line under the input while a background turn exists: `⠼ agent · 0:42 · Bash: npm test`, then `✓ reply ready · Ctrl+Space`.
