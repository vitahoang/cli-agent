# 3. Use each vendor's CLI and login; never handle API keys

**Context.** The user wants it to work with "all types of AI subscription".

**Decision.** `cli-agent` drives the vendors' own CLIs (claude, codex, gemini, copilot, opencode, or a custom command) and inherits their login/subscription. It stores no credentials.

**Consequences.** Subscriptions (Claude Pro/Max, ChatGPT, Google, Copilot) work without API keys; OpenCode covers API-key and local-model users. A backend is only available if its CLI is installed and on PATH.
