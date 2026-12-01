# Glossary

- **Agent mode** — a shell state toggled by a key (default `Ctrl+Space`). While on, pressing Enter sends the typed line to the active backend instead of running it as a shell command. Off by default in every new shell.
- **Backend** — an AI coding CLI that `cli-agent` drives in headless mode (Claude Code, Codex CLI, Gemini CLI, GitHub Copilot CLI, OpenCode, or a user-defined *custom* backend). Each backend logs in with its own vendor CLI; `cli-agent` never stores API keys.
- **Permission mode** — the backend's *own* approval/sandbox setting, under its *native* name (e.g. Claude's `manual`, `acceptEdits`, `plan`, `auto`). Not unified across backends. `Shift+Tab` cycles the modes the active backend actually supports.
- **Conversation** — one backend session, scoped to a (folder, backend) pair. Follow-up messages resume it; `/new` forgets it.
- **Shell integration** — the thin per-shell layer (zsh, bash, fish, PowerShell) that owns keybinds, the prompt marker and Enter handling, and calls the `cli-agent` core binary.
- **Core** — the single Go binary `cli-agent`: config, backend adapters, conversations, terminal context, output rendering.
- **Marker** — the indicator shown before the input while agent mode is on, e.g. `✦ claude [manual] ❯`.
- **Terminal context** — recent output (~50 lines) or, failing that, the last command and its exit code, sent along with a message so "fix this" works.
