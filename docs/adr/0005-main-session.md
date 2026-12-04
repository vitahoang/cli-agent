# 5. One main conversation per backend by default

**Context.** M1 scoped each conversation to a (folder, backend) pair. With warm sessions that means one warm backend process per folder: about 170–270 MB each for Claude Code, for 10 minutes after each use. The user sees cli-agent as a command-line helper rather than a per-project coding agent: "we should only keep 1 master session at the root folder, since this session is to handle work for cli and command request".

**Decision.** As the user decided (spec [2026-12-04 §4](../specs/2026-12-04-main-session-setup-check-design.md)):
- By default each backend has one **main session**, shared by every shell and folder.
- Its backend process runs in `$HOME`.
- Every message says where the shell is: its folder, plus the git repo root and branch when inside a repo.
- A second message while a turn runs waits behind it, showing the normal status animation.
- `session.scope = "folder"` keeps the M1 per-folder behaviour as an option.

**Consequences.**
- One warm process per backend, and context carries over between tabs and folders.
- `/new` resets the conversation for every shell.
- Claude Code's file access is rooted at `$HOME`. Paths outside it follow the backend's own permission rules.
- The user decided: "log every env to that master env file and the session should know which env to use", and "knows which tab the command came from to load the right env". Every tab's environment is recorded, and the shared process runs each turn's commands with the sending tab's environment, through a Bash PreToolUse hook for Claude Code and its own environment API for a backend that has one. There are no restarts. The recorded env files hold secrets, so they are private (0600) and deleted when their shell is gone.
- Two tabs can no longer work in parallel on the same backend. Their turns run one after another.
