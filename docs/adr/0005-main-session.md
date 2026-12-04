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
- A message from a shell with a different environment restarts the shared process with that environment (the user chose "restart on change" over keeping the first shell's environment), so tabs with different `AWS_PROFILE` or virtualenvs pay one cold start when they alternate.
- Two tabs can no longer work in parallel on the same backend. Their turns run one after another.
