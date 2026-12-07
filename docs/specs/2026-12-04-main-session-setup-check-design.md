# Main session, setup check and smoother daemon — design

Date: 2026-12-04. Status: draft for approval. Builds on
[the M1 design](2026-12-01-cli-agent-design.md) (§11 warm sessions) and
[ADR 4](../adr/0004-warm-session-daemon.md).

**[user]** marks what the user decided; **[builder]** marks my own calls.

## 1. Intent

cli-agent is a helper for work at the command line: "why did this fail", "what's
the command for…", "fix this". It is not a per-project coding agent. So the user
wants **one main conversation**, not one per folder: whatever tab or folder you
are in, you talk to the same assistant, which already has the earlier context.
That also means one warm process per backend instead of one per folder, which
answers the memory question raised by jcode's benchmarks (~170–270 MB per Claude
Code process).

The rest of this milestone comes from studying jcode (github.com/1jehuang/jcode):
- a **setup check** that explains why something doesn't work, including keys that
  the terminal or OS takes first;
- a note when a reply was slow because the provider's **prompt cache was cold**;
- **daemon upgrades that don't kill running replies**;
- **herdr** status reporting;
- a **`/resume`** list of past conversations;
- **CI**.

## 2. Goals

1. **Main session [user].** By default each backend has one conversation shared
   by every shell and folder, running with `$HOME` as its working folder.
2. **Where you are [user].** Every message carries the shell's current folder
   and, inside a git repo, the repo root and branch, so "what's in this folder"
   works from anywhere.
3. **Two tabs at once [user].** A second message while a turn runs waits for it.
   The waiting tab just shows the usual connecting/thinking animation: no extra
   message.
4. **Per-folder stays available [user].** `session.scope = "folder"` brings back
   the M1 behaviour (one conversation per folder and backend). The default is
   `"main"`.
5. **Setup check [user].** `cli-agent doctor` runs ordered checks, each PASS /
   FAIL / skip with a one-line hint on failure, in tiers (§5).
6. **Key conflicts [user].** Detect when the terminal or OS already uses one of
   cli-agent's keys, report it in `doctor`, and warn once in the shell per
   distinct set of conflicts.
7. **Cold-cache note [user].** When a reply mostly *created* prompt cache rather
   than reading it, say so in one dim line after the reply.
8. **Upgrades without lost replies [user].** A new cli-agent version replaces
   the daemon without cutting off a reply that is streaming in another shell.
9. **herdr [user].** Inside a herdr pane, report `working` / `idle` to herdr.
10. **`/resume` [user].** List recent past conversations of the active backend
    and switch back to one.
11. **CI [user].** `make check` runs on every push and pull request.

## 3. Non-goals

- Soft interrupt / type-ahead while a reply streams (later; noted in §10).
- Any change to logins: still vendor CLIs only ([ADR 3](../adr/0003-vendor-cli-auth-only.md)).
- Telemetry of any kind.
- Key-conflict detection for terminals other than Ghostty, and for remappers
  (Karabiner etc.) [builder]: Ghostty is the one in use; others can be added
  as separate adapters later.

## 4. Main session

### 4.1 Behaviour

- **Scope.** A conversation key is `(scope, backend)`. With `scope = "main"`
  the folder part is fixed, so all shells share it; with `"folder"` it is the
  M1 folder rule (git root, else physical `$PWD`). [user]
- **Working folder of the backend.** The main session's backend process runs in
  `$HOME` [user]. Claude Code can then reach any project under home. Files
  outside `$HOME` (e.g. `/etc`) may need permission in strict modes; that is the
  backend's own rule and is not worked around. [builder]
- **Location line [user].** Each message's context starts with one line, before
  the terminal context:
  `Shell location: /abs/cwd (git repo /abs/root, branch main)`; without git
  only the folder. It is sent in folder scope too (harmless). It is not
  redacted (a path), but it is sanitized like the rest of the context. [builder]
- **Concurrency [user].** Turns of a conversation run one at a time: a second
  `ask` waits for the running one (on the conversation lock, see §12.2), and
  until its turn starts the client shows its normal "connecting…" status.
  There is no time limit on waiting [builder]; Ctrl+C while waiting cancels
  that message only, without touching the running turn. This holds on the
  warm and the cold path alike. [builder]
- **`/new`** starts a new main conversation for every shell. A turn running in
  another shell finishes in the old conversation. [builder]
- **Moving from M1.** Existing per-folder conversations are kept on disk and are
  used again if the user switches to `scope = "folder"`. The main session starts
  empty. [builder]

### 4.2 `/resume` [user]

- Every conversation cli-agent starts is remembered in a small per-backend index:
  session id, scope key, start time, and the first message (cut to 60 characters,
  sanitized, secrets redacted). The last 20 are kept. [builder]
- `/resume` prints a numbered list for the active backend (newest first, with
  age and first message); `/resume N` switches the current scope to that
  conversation (the next message resumes it). `cli-agent resume [N]` is the CLI
  form. A full-screen picker is not needed. [builder]
- The warm process for the old conversation is dropped and a warm one for the
  chosen conversation started, as after `/new`.

## 5. Setup check: `cli-agent doctor` [user]

Tiers, in the style of jcode's provider doctor:

| Tier | Flag | Cost | Checks |
|---|---|---|---|
| offline | (default) | none | binary and version; config parses; shell integration loaded (`CLI_AGENT_PLUGIN_VERSION` env exported by the plugin) [builder]; daemon reachable and same version; socket path length; key conflicts |
| login | `--login` | none | each installed backend's CLI is found and reports a logged-in state (its own status command, e.g. `claude auth status`) |
| full | `--full` | a little quota | one real turn through the daemon for the default backend, with its time |

- Output: one line per check, `PASS` / `FAIL` / `skip` / `WARN`, then a verdict
  naming the first failure and what to try next. `--json` for scripts. Exit
  status 1 when any check fails. [builder]
- **Socket path length.** A unix socket path must fit in ~104 bytes (macOS) /
  108 (Linux). When `$XDG_RUNTIME_DIR/cli-agent/daemon.sock` is too long, the
  daemon uses `/tmp/cli-agent-<uid>/daemon.sock` instead (directory 0700, owned
  by the user, otherwise refused as today), and doctor reports which one is in
  use. Today a long path makes every ask silently fall back to the cold path
  with `connect: invalid argument` (found by the e2e suite). [builder]

### 5.1 Key conflicts [user]

- **Sources:**
  - Ghostty: `ghostty +list-keybinds` gives the effective bindings (defaults
    plus the user's config). Run only when `TERM_PROGRAM=ghostty` or the binary
    exists. [builder]
  - macOS: the enabled entries of `com.apple.symbolichotkeys`. Important:
    `Ctrl+Space` is the default "select previous input source", used by anyone
    typing Vietnamese.
- **Our keys:**
  - the toggle (default `Ctrl+Space`);
  - mode (`Shift+Tab`), backend (`Alt+A`), newline (`Alt+Enter`);
  - any override via `CLI_AGENT_KEY_*`.
- **Code layout [builder]:** parsing and diffing are pure functions, unit-tested
  on sample outputs. Only a thin wrapper runs the commands.
- **Report:** `doctor` lists each conflict with its fix: "set
  `CLI_AGENT_KEY_TOGGLE` to another key, or unbind it in Ghostty/macOS".
- **Shell warning:** when agent mode is turned on, if the cached conflict set
  differs from the last one warned about, print one dim line pointing to
  `cli-agent doctor`, then stay quiet until the set changes (jcode's debounce).
- **Never in the start-up path [builder]:** the scan runs in the background
  during `warm` at most once a day. The result is cached in the state dir, and
  the plugin only reads a small cache file.

## 6. Cold-cache note [user]

- **Claude.** The stream reports `cache_creation_input_tokens` and
  `cache_read_input_tokens` (in `message_start` usage and the final `result`).
  The adapter emits a new `event.Usage{CacheRead, CacheWrite}`. [builder]
- **When to show it [builder]:** if a turn wrote more than 2,000 cache tokens
  and wrote more than it read, the renderer prints a dim
  `(cold cache: this reply built the prompt cache, so it was slower)` after the
  reply. The threshold lives in config (`render.cold_cache_note`, a token count,
  0 = off).
- **Other backends** report it when their stream has the data; none is required.

## 7. Daemon upgrades without lost replies [user]

(Superseded in its mechanics by §12.7–9: drain in place, no second daemon meanwhile.)

Today a version mismatch makes the old daemon exit at once, which ends replies
streaming in other shells. New behaviour [builder]:

1. **Drain the old daemon.** A client that finds an older daemon sends a new
   `upgrade` op instead of `stop`. The old daemon stops listening and removes
   its socket path, so a new daemon can start at once on the same path. It
   releases its lifetime lock, finishes the turns already running on open
   connections, ends every idle warm process, then exits. It exits after 10
   minutes at most.
2. **Start the new daemon** right away. It serves new asks, and their warm
   processes are rebuilt on demand: one cold start each.
3. **Releasing the lifetime lock** is safe because the socket path is already
   gone, so no client can reach the old daemon any more.
4. **Version 2 daemons** don't know `upgrade` and answer with an error. For
   those, the client falls back to today's `stop`, once.

## 8. herdr [user]

- **When:** `HERDR_PANE_ID` is set and the `herdr` binary is found
  (`HERDR_BIN_PATH`, else `PATH`).
- **What:** `cli-agent ask` reports `working` when a turn starts and `idle` when
  it ends, through herdr's agent-report command. Failures are ignored, and each
  call has a 1 s time limit.
- **Contract:** the exact command and arguments come from herdr's documentation
  or source. If herdr has no stable documented interface, the task stops and
  asks. [builder]

## 9. CI [user]

- GitHub Actions on push and pull request:
  - `make check` on ubuntu-latest and macos-latest (Go, zsh 5.9, the zpty and e2e
    suites);
  - `go vet ./...` and `go test ./...` on windows-latest.
- The start-up budget test runs with a larger budget on CI runners, which are
  noisy (`CLI_AGENT_STARTUP_BUDGET_MS=50`). [builder]

## 10. Left for later

- Soft interrupt (type a message while a reply streams; it is delivered when the
  model is between steps).
- Key-conflict adapters for other terminals.
- A memory figure per warm process in `daemon status` (less needed now that there
  is one process per backend).

## 11. Private backend (not in this repository)

The user also wants an adapter for an internal tool. It is designed and built in a
private repository on top of this one [user], so it is not described here. Two
constraints apply to this repository [builder]:
- Registering a backend stays a one-line change in one file.
- The `Backend` and `Warmer` interfaces must allow a backend whose warm process is
  a local HTTP server rather than a stdio stream. In practice, the warm
  interface is defined over a turn: start, send, events, interrupt, set mode. It
  is not tied to writing lines to stdin.

## 12. Settled details (from the builder check)

All **[builder]** unless marked otherwise.

**Main session and queueing**

1. **Main key.** The conversation key in main scope is the literal `main-<backend>` (e.g. `main-claude`), never a folder, so it can't collide with folder scope in `$HOME`.
2. **Who queues.**
   - **The conversation lock, on both paths.** `ask` takes the per-conversation file lock *before* it reads the stored/pending id and builds its request, and holds it through the whole ask, warm or cold. The wait has no time limit; Ctrl+C cancels it (exit 130, nothing sent). Waiters poll the lock (every 20 ms), so they get it in roughly arrival order, not strictly first come first served. Why:
     - a queued request built before the turn ahead of it ran would carry a stale id (no stored id yet → a new id of its own → the warm process replaced, the first turn's context lost; or a second "new" session under the same preset id → a silent fork). Read after the previous turn, it continues that conversation;
     - `reset` (`/new`, `/resume`) takes the same lock, so it waits for a running turn instead of being undone by that turn storing the old id when it ends;
     - a cold run and a warm turn never run on the same session at once.
   - **Belt and braces:** a turn stores its session id only if the stored id is still the one it loaded (or none).
   - **The daemon's queue** (protocol v3, below) stays as a safety net for clients that do not hold the lock (old or foreign clients): FIFO per conversation for those clients, and each turn applies its own mode.
3. **Protocol v3.**
   - A queued ask receives `{"queued":true}` right away. That tells "queued" apart from "wedged", since the 3 s `accepted` timeout only applies until the first frame. It then receives `accepted` when its turn starts.
   - The client shows its normal "connecting…" status meanwhile.
   - A queued ask whose conversation's process dies still runs, on a new process.
4. **Working folder.** In main scope the request's `cwd` is `$HOME`. The location line says so: `Shell location: /abs/cwd (git repo /abs/root, branch b). Your tools run in $HOME, so use absolute paths.`
5. **Location line inputs.**
   - The client reads `.git/HEAD` directly and never runs git:
     - a `.git` file (worktree or submodule) is followed through its `gitdir:`;
     - a detached HEAD shows a 7-character hash.
   - The line is sent on the cold path too. It doesn't count against the context caps.
6. **`/resume` lists only the current scope's conversations.** Claude Code stores sessions per launch folder, so a conversation can only be resumed by a process started in the same folder.
   - **Effect:** `/resume N` sets the stored id for the current key for every shell, the same as `/new`. It also clears a pending id. A turn still running in another shell finishes first, because `/resume` waits for the conversation lock like `/new`. (Waiters get the lock in roughly arrival order; only the daemon queue, for clients without the lock, is strictly FIFO.)
   - **Index entries:** written when a turn has reported its session id (successful or not), so pre-warmed ids that were never used aren't listed. M1 conversations aren't backfilled.

6a. **Environment: one process, each tab's own environment [user].** The user wants every tab's environment recorded, with the session knowing which tab a message came from and loading that tab's environment. There is no restart on an environment change.
    - **Recording [user].** Each `ask` records its tab's environment in the cli-agent env folder, `$XDG_STATE_HOME/cli-agent/env/`.
      - One file per tab, named by a tab id (shell pid plus tty) that the plugin passes along.
      - The files hold `export` lines; ADR 4's volatile variables (`PWD`, `SHLVL`, `TERM`, `CLI_AGENT_*`, …) are left out.
      - [builder] The folder is mode 0700 and the files 0600. They hold whatever the shell exported, secrets included. They are never logged or shown, and a tab's file is deleted once its shell process is gone (checked at each write).
    - **Loading the right one [user].** Before writing a turn, the daemon copies the sending tab's file to `env/current.sh`, atomically. Turns of a conversation run one at a time, so `current.sh` always belongs to the running turn.
    - **Claude Code [builder, tested on the real CLI 2026-12-04]:**
      - The warm process gets a PreToolUse hook for Bash through its own `--settings`, never the user's settings. The hook is `cli-agent hook bash-env`, which prefixes each command with `. <env>/current.sh >/dev/null 2>&1;`.
      - Tested: the file is read on every command, so a change between turns is seen. `manual` mode still refuses the command, because the hook approves nothing.
      - `CLAUDE_ENV_FILE` does *not* work for this: Claude Code reads it only once, at start-up.
    - **Backends with a session environment API** set it before each turn instead (e.g. the private backend, §11).
    - **No restarts [builder].** The environment is no longer part of the warm process's fingerprint in main scope. The process itself (and so its MCP servers and its own proxy/API settings) keeps the environment it started with until `/new` or its idle timeout. Only commands follow the tab. The `busy` answer goes away: a turn just waits its turn.
    - **Main session only [builder, T4].** The hook and `current.sh` are used by Claude Code's main session only. A folder conversation keeps M1's behaviour (its process starts with the tab's environment and is replaced, idle, when it changes): several folder turns can run at once, which one `current.sh` could not serve, and the main conversation's turns are serialized by its lock. The client, not the daemon, records the tab and copies it to `current.sh`, right after taking the conversation lock (held for the whole ask, warm or cold), so the cold path is covered too and the daemon needs no file access; the request carries only the settings path, whose presence drops the environment from the fingerprint. Without `CLI_AGENT_TAB` (no plugin) the tab is the parent process. The hook also unsets, with `builtin unset -v` (not `command`, which under zsh looks for an external program), the variables the process inherited from the tab that started it and the asking tab does not have: every variable in the hook's environment that the tab's file does not export, except a keep-list (volatile names and cli-agent's own `CLI_AGENT_*`, the shell specials above and `TERM`, `CLAUDECODE` and `CLAUDE_*`, and `HOME`, `USER`, `LOGNAME`, `SHELL`, `TMPDIR`, `PATH`). When the tab could not be recorded (the neutral file) it unsets everything except the keep-list and the locale (`LANG`, `LC_*`). With no file or an unknown format it unsets nothing. Besides ADR 4's volatile list, `TERM` and shell specials that are read-only or act on assignment (`UID`, `EUID`, `PPID`, `SHELLOPTS`, `BASHOPTS`, zsh's `USERNAME`, …) are not recorded.
    - **Working folder [builder].** Commands don't `cd` to the tab's folder: that would undo Claude's own `cd` between commands. The location line gives the folder instead.

**Daemon upgrade (replaces §7 steps 1–3)**

7. **Version.** The daemon reports its build version plus its executable's path and modification time in `status`. A client whose own values differ asks for an upgrade, so dev rebuilds count too.
8. **Upgrade by draining in place.**
   - The `upgrade` op makes the old daemon stop *starting* turns. It keeps its socket, so interrupts and `status` still reach running turns. It finishes the running turns, then exits.
   - Asks arriving meanwhile get `queued` and wait (their own turn starts on the new daemon). The client then retries the connection until the new daemon answers.
   - Nothing runs in two daemons at once, so "session already in use" can't happen.
   - A drain lasting more than 10 minutes kills the remaining turns, whose clients exit 1 as a lost connection.
9. **Handshake.**
   - `upgrade` is accepted whatever the request's `v`. It's the one op exempt from the version check.
   - A v2 daemon answers it with its version error, and the client then sends `stop`, once.
   - A client never replaces a daemon whose protocol is *newer* than its own; it runs cold with a dim notice. A dev build only replaces a daemon built from the same executable path.

**Interfaces (§11)**

10. **The warm interface becomes turn-level:** `Warm(req) (WarmSession, error)`, and `WarmSession` has `Turn(ctx, TurnRequest) (<-chan event.Event, error)`, `Interrupt()`, `SetMode(ctx, mode)` and `Close()`.
    - The stdio line encoding moves into the Claude adapter, and the manager only drives sessions.
    - Backends with no one-shot command implement an optional `Runner` (`Run(ctx, req) (<-chan event.Event, error)`) for the cold path.
11. **Session ids.** Each backend validates its own ids (`ValidSessionID`): Claude keeps UUIDs. A backend that creates ids itself reports them from `Warm`.
12. **Registration** stays a blank import in `internal/cli/list_cmd.go`. Alt+A, `default_mode.<b>` and doctor's tiers are driven by the registry.

**Doctor and key conflicts**

13. **Effective keys.** The plugin exports `CLI_AGENT_KEYS` with its effective bindings (`toggle=^@ mode=^[[Z backend=^[a newline=^[^M`). Doctor and the scan read it, and a pure function maps zsh notation to chords. `Ctrl+J` is not checked, because it is a standard terminal newline.
14. **Shells.** zsh only for now; M2 shells add the same export and warning.
15. **Plugin version.** `CLI_AGENT_PLUGIN_VERSION` holds the plugin's protocol number, compared with the binary's expected one.
16. **The scan** runs in the daemon (long-lived), at most once a day and when `warm` asks.
    - It writes `keymap.json` to the state dir. The "last warned" signature is global.
    - What doesn't count: macOS shortcuts that are disabled, and Ghostty `unconsumed:` bindings (they pass the key through).
17. **Socket fallback.**
    - **Path:** `/tmp/cli-agent-<uid>/daemon.sock`, used when the preferred path is longer than 100 bytes, computed the same way by every client.
    - **Rules:** same lock, ownership and mode rules as today.
    - **Doctor:** only probes the daemon, never starts it.

**Cold cache, herdr, CI**

18. **Cold-cache numbers** come from the final `result` usage (cumulative). `event.Usage` is a new event kind in protocol v3. The note shows on the cold path too, never in non-TTY output, and "wrote more than it read" is fixed.
19. **herdr.**
    - `working` from the moment the ask is sent, including the time it waits in a queue; `idle` on done, error or Ctrl+C.
    - Cold runs report too.
20. **CI.**
    - Windows `go test` failures are fixed when small; otherwise the test is skipped on Windows with a reason.
    - The private repo has no CI for now.
