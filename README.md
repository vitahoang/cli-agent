# cli-agent

Chat with an AI coding agent right at your shell prompt. Press **Ctrl+Space** and
your prompt becomes an agent prompt: type plain language, press Enter, and the
answer streams inline. Press Ctrl+Space again to get your normal shell back.

cli-agent drives the vendor CLIs you already use and are already logged in to
(Claude Code today; Codex, Gemini, Copilot and OpenCode are planned). It never
handles API keys.

> Status: milestone 1 — Go core + Claude Code + zsh. bash, fish, PowerShell,
> more backends and packaged releases are coming. See `docs/`.

## Keys (agent mode)

| Key | Off | On |
|---|---|---|
| `Ctrl+Space` | turn agent mode on | turn it off |
| `Shift+Tab` | unchanged | next permission mode (`manual` → `acceptEdits` → `plan` → `auto`) |
| `Alt+A` | unchanged | next installed backend |
| `Up` / `Down` | unchanged | agent-mode history |
| `Ctrl+J` / `Alt+Enter` | unchanged | insert a newline |
| `Enter` | run the command | send the line to the AI |

In agent mode: `/new` starts a fresh conversation for this folder, `/exit`
leaves agent mode, `/agent [name]`, `/mode [name]`, `/help`, and `!cmd` runs
`cmd` as a normal shell command.

Conversations are kept per folder (git repo root when inside a repo) and per
backend. Recent terminal context (tmux) or your last command and its exit code
is sent along, with obvious secrets redacted; turn it off with
`cli-agent config set context.enabled false`.

In `manual` mode Claude can't ask you for permission inline, so actions that
need approval are refused and reported — press Shift+Tab to change mode.

## Install (zsh, from source)

Requires Go ≥ 1.22, zsh ≥ 5.8 and a logged-in `claude` CLI.

```sh
git clone <repo> ~/Code/cli-agent && cd ~/Code/cli-agent
make build && ln -sf "$PWD/bin/cli-agent" ~/.local/bin/cli-agent
```

**oh-my-zsh:** link the repo as a custom plugin and add it to `plugins=(...)`
*before* `zsh-syntax-highlighting`:

```sh
ln -s ~/Code/cli-agent ~/.oh-my-zsh/custom/plugins/cli-agent
# ~/.zshrc: plugins=(git zsh-autosuggestions cli-agent zsh-syntax-highlighting ...)
```

**antidote / zinit / zplug / antigen:** point them at the repo; they pick up
`cli-agent.plugin.zsh`. **Plain zsh:** `source ~/Code/cli-agent/cli-agent.plugin.zsh`.

Settings (set before the plugin loads): `CLI_AGENT_KEY_TOGGLE`,
`CLI_AGENT_KEY_MODE`, `CLI_AGENT_KEY_BACKEND` (shell key notation),
`CLI_AGENT_COLOR`, `CLI_AGENT_BIN`. Core settings live in
`~/.config/cli-agent/config.toml` (`cli-agent config path|get|set|edit`).

## Development

`make check` runs `go vet`, the Go tests, the zsh integration tests (zpty) and
the start-up budget test (plugin must add < 20 ms to shell start-up).

## License

MIT
