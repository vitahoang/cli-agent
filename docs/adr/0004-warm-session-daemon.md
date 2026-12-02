# 4. Warm sessions through a per-user daemon

**Context.** Every message paid ~3 s of `claude` start-up (≈2 s of it MCP servers). The user wanted only the first message of a conversation to pay it ("nếu đẹp thì chỉ mất lần đầu thôi"). A warm `claude -p --input-format stream-json` process answers later turns with model time only, takes live permission-mode changes as control requests, and survives an `interrupt` control. See spec §11.

**Decision.** As the user accepted in spec §11: a per-user background process `cli-agent daemon`, started on demand by `ask`/`warm`, listens on `$XDG_RUNTIME_DIR/cli-agent/daemon.sock` (fallback: the state dir; directory 0700) and keeps one warm backend process per conversation (folder + backend). `cli-agent ask` stays the only entry point; on any daemon problem it runs the backend cold, as before, with one dim notice. Idle processes stop after 10 minutes; the daemon exits when it holds none. Ctrl+C sends the interrupt control; a turn that has not ended 2 s later has its process group killed.

Builder's calls made while hardening it (W2 review):
- **One daemon per directory** is decided by an exclusive `flock` on `<socket dir>/daemon.lock`, held for the daemon's whole life. Only the lock holder removes a stale socket, and on exit it removes the socket path only if the inode is still its own.
- **Environment per request.** Each `warm`/`ask` carries the client's full environment; a process is spawned with it and its `PATH` locates the backend binary (spec §7a-17: the user's environment is passed through unchanged). A process records a hash of it (with backend, cwd, model, MCP setting) and is replaced, when idle, by a request with another fingerprint; busy, the request gets `busy`. The environment is never logged or reported by `status`.
- **Verified mode changes.** Only the turn that needs a mode sends `set_permission_mode` and waits (5 s) for the matching `control_response`. Claude refuses some changes at runtime (`bypassPermissions` on a process not launched with it); a refusal or no answer kills the process and starts a new one with `--permission-mode` on its command line (resuming the session), else the ask fails with `mode_change_failed`. `warm` never writes control lines.
- **Liveness.** An ask gets `{"accepted":true}` as soon as its slot is reserved; `status`, `warm`, `drop`, `interrupt` and `stop` answer at once even during a turn. Writes to a backend's stdin never block the request path; a client that stops reading for 60 s (e.g. Ctrl+Z) is cut off and its turn interrupted.

**Consequences.**
- About 255 MB RSS per warm process, for up to the idle timeout.
- The environment is a snapshot per request: a variable changed in the shell reaches the backend on the next ask (a changed environment replaces the idle process, costing one cold start). Shell bookkeeping (`_`, `OLDPWD`) is not part of the fingerprint.
- The trust boundary is the user id: the socket lives in a 0700 directory and the daemon checks the peer's uid (SO_PEERCRED on Linux, getpeereid on macOS). Any process of the same user can drive the daemon, as it could run `claude` itself.
- On Linux warm processes get `Pdeathsig` and die with the daemon; macOS has no equivalent, so a daemon killed with SIGKILL leaves its warm processes until their stdin closes (they exit on EOF).
- `sudo -E cli-agent …` may create the runtime directory owned by root. The daemon then refuses that directory (wrong owner) and `ask` uses the cold path until it is removed: a denial of service of the warm path only, never a privilege problem.
- Windows has no daemon until named pipes (M2) and always runs cold.
