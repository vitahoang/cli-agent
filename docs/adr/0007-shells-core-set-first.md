# 7. More shells: the core set first, Windows second

**Context.** Milestone 2 adds bash, fish and PowerShell 7 for public users (spec [2026-12-08](../specs/2026-12-08-more-shells-design.md)). The zsh plugin has grown to ~1,300 lines, a large share of them background turns (ADR 6): the status line under the input, the exit and `^D` guard, and the `attach`/`status-feed` plumbing. Each relies on zsh-specific async redraw (`zle -F`, `POSTDISPLAY`). Windows also lacks three things the core needs before PowerShell can ship there: the conversation lock (`LockFileEx`), killing a backend's whole process tree (job objects), and a daemon transport (named pipes).

**Decision.** As the user accepted on 2026-12-08:
- **Every new shell gets the core set first** (see the glossary). Background turns and the status line follow in a later spec, one shell at a time.
- **Milestone 2 is split.**
  - **M2a:** bash, fish and PowerShell on Linux and macOS.
  - **M2b:** PowerShell on Windows: `LockFileEx` first, then job objects, then the named-pipe daemon.
- **One shell per branch,** landing in the order bash, fish, PowerShell. Each has its own PTY tests in CI.
- **ble.sh is an enhancement, not a requirement.** Plain bash ≥ 4.4 with readline must work on its own.

**Consequences.**
- After M2a, zsh is the only shell with background turns. The README's per-shell feature table must say so.
- Until M2b, the PowerShell module refuses to load on Windows with a one-line notice, because concurrent asks there are not locked.
- The core (Go) must not assume a shell. Anything shell-specific it reads, such as key notation in `CLI_AGENT_KEYS` or the doctor's install hint, is keyed on the new `CLI_AGENT_SHELL` export.
