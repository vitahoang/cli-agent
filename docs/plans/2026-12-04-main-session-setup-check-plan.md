# Main session, setup check and smoother daemon — plan

Spec: [2026-12-04 design](../specs/2026-12-04-main-session-setup-check-design.md) (§12 has the settled details; read it first). ADRs 4 and 5.

Rules, the same as before:
- TDD: show each failing test before the code that passes it.
- `make check` is green after every task, with one commit per task.
- Tasks marked **risky** get a review as soon as they're built; the whole branch gets one at the end.
- Implementers run on sonnet; reviewers on opus.

Order and dependencies:

| Task | Depends on |
|---|---|
| T1 | — |
| T2 | T1 |
| T3 | T2 |
| T4 | T3 |
| T5 | T3 |
| T6 | T2, T3 |
| T7 | — (can run in parallel with T1–T6) |
| T8 | T7 |
| T9 | T7 |
| T10 | T1 |
| T11 | — |
| T12 | after the others |

Disjoint files may run in parallel in worktrees: T7, T11 and T12 alongside the T1 chain.

## T1 Turn-level warm interface (refactor, no behaviour change) — risky (concurrency), hard

- **Files:**
  - `internal/backend/backend.go`: replace `Warmer` with `Warm(ctx, req) (WarmSession, error)`. `WarmSession` has `Turn(ctx, TurnRequest) (<-chan event.Event, error)`, `SetMode(ctx, mode) error`, `Interrupt() error`, `Close() error` and `SessionID() string`. Add `Runner` (optional cold path) and `ValidSessionID(string) bool`.
  - `internal/backend/claude/warm.go`: the stdio implementation, with today's encode and parse logic moved inside.
  - `internal/daemon/manager.go`, `proto.go`: the manager drives `WarmSession`s and stops writing lines itself; session-id validation goes through the backend.
  - Tests in all three packages; the fakes are adapted.
- **Behaviour:** none visible. Every existing daemon, cli and e2e test passes unchanged, apart from the mechanical fake updates.
- **Tests:**
  - the Claude adapter's `WarmSession` over the existing fixtures (two turns, interrupt, set-mode error);
  - the manager with a fake `WarmSession` (no processes), covering the existing manager cases.
- **Verify:** `go test -race ./internal/...` and `make check`, both green.

## T2 Protocol v3: queue, `queued` frame, `event.Usage` transport — risky (concurrency)

- **Files:** `internal/daemon/{proto,server,manager,client}.go`, `internal/cli/ask_warm.go`, plus tests.
- **Behaviour:**
  - The version becomes 3.
  - FIFO queue per conversation: a queued ask gets `{"queued":true}` at once and `accepted` when its turn starts. The 3 s accept timeout only covers the time to the first frame. `busy` is removed.
  - Ctrl+C while queued removes that ask from the queue (exit 130) and leaves the running turn alone.
  - A queued ask whose conversation's process died runs on a new process.
  - The new event kind `usage` is carried end to end (it's rendered in T10).
  - Version mismatch: v2 daemons are still replaced with `stop` (T6 changes this).
- **Tests:**
  - two asks on one key: the second gets `queued`, then both complete in order on one process;
  - Ctrl+C on the queued ask: the running turn is unaffected and the queue is empty;
  - a process killed while asks wait;
  - the `usage` frame round-trips;
  - e2e: two zsh sessions (two zpty names) on the same backend; the second shows its status and gets its reply after the first.
- **Verify:** `make check`, plus `go test -race ./internal/daemon/... ./internal/cli/...`.

## T3 Main session scope and location line

- **Files:**
  - `internal/config/config.go`: `session.scope` = `main` | `folder`, default `main`.
  - `internal/session/store.go`: key `main` per backend.
  - `internal/cli/ask.go`, `ask_warm.go`, `warm_cmd.go`, `session_cmd.go`.
  - `internal/termctx/location.go` (new): the location line, plus the `.git/HEAD` reader (worktree `.git` files, detached HEAD as a 7-character hash).
  - Tests.
- **Behaviour:**
  - In main scope every shell uses key `main`, and the backend runs in `$HOME` (the request's cwd is `$HOME`).
  - Every prompt starts with the location line (§12.4), on the cold path too.
  - The cold path waits on the conversation lock with no limit, and Ctrl+C cancels the wait.
  - `/new` and `cli-agent reset` reset the current scope's conversation.
  - Folder scope behaves exactly like M1.
- **Tests:**
  - the git reader on fixture trees: a normal repo, a worktree, detached HEAD, no repo;
  - the location line's text;
  - keys in both scopes;
  - two folders in main scope: one stored id, one warm process (e2e: two `cd`s, follow-up says `ECHO 2`);
  - folder scope: two processes;
  - the cold lock waits, then proceeds.
- **Verify:** `make check`.

## T4 Per-tab environment — risky (permissions, secrets)

- **Files:**
  - `shell/cli-agent.zsh`: pass the tab id (`$$:$TTY`) as `CLI_AGENT_TAB`; export `CLI_AGENT_KEYS` (used by T8).
  - `internal/envtab/` (new): write tab files as `export` lines without volatile variables, in a 0700 folder with 0600 files and atomic writes; prune tabs whose shell pid is gone; copy a tab to `current.sh`.
  - `internal/daemon/manager.go`: copy the tab file before each turn; in main scope the fingerprint has no environment.
  - `internal/backend/claude/claude.go`: warm argv gains `--settings <file>`, whose JSON holds only the Bash PreToolUse hook. That file is written once per daemon in the state dir.
  - `internal/cli/hook_cmd.go` (new): `cli-agent hook bash-env` reads the hook JSON on stdin and prints the `updatedInput` with the command prefixed by `. <env>/current.sh >/dev/null 2>&1;`. It never sets a permission decision.
  - Tests.
- **Behaviour:** one warm process serves tabs with different environments, and each turn's Bash commands see the sending tab's values. Permission modes are unchanged.
- **Tests:**
  - file modes;
  - volatile variables excluded;
  - quoting of awkward values (newlines, quotes, `$`);
  - pruning;
  - the hook's output JSON;
  - the hook never emits `permissionDecision`;
  - e2e with the fake claude extended so `echo $X` reports the env file it would source: two tabs with `X=one` / `X=two` on one process, each reply showing its own value;
  - an opt-in check in `make e2e-real`: real Claude, two env values in `auto`, and `manual` still refused.
- **Verify:** `make check`; `make e2e-real` locally (it uses a little quota).

## T5 `/resume`

- **Files:**
  - `internal/session/index.go` (new): per-backend index of the last 20 entries (id, scope key, start time, first message cut to 60 characters, sanitized and redacted). Written when a turn reports its session.
  - `internal/cli/resume_cmd.go` (new): `cli-agent resume [N]`.
  - `shell/cli-agent.zsh`: `/resume` and `/resume N`, which then warm the chosen conversation; `/help` text.
  - Tests.
- **Behaviour:** as spec §4.2 and §12.6. Only the current scope's entries are listed.
- **Tests:**
  - index cap and order;
  - redaction of the first message;
  - resume sets the stored id and clears the pending id;
  - zsh: `/resume` prints the list and `/resume 2` calls `resume 2` then `warm`;
  - e2e: two conversations, then resume the first, and the follow-up continues it.
- **Verify:** `make check`.

## T6 Upgrade by draining in place — risky (concurrency)

- **Files:** `internal/daemon/{proto,server,manager,run}.go`, `internal/cli/ask_warm.go`, `internal/cli/daemon_cmd.go` (status shows build and executable), plus tests.
- **Behaviour:**
  - `status` reports the build version, executable path and modification time.
  - A client with different values sends `upgrade`, which bypasses the version check.
  - The old daemon stops starting turns, keeps its socket, finishes running turns, then exits; after 10 minutes it kills what's left.
  - Clients that arrive meanwhile get `queued` and retry against the new daemon.
  - A v2 daemon answers with a version error, and the client sends `stop` once.
  - A client never replaces a newer-protocol daemon (cold run with a dim notice).
- **Tests:**
  - an upgrade while a turn streams: the turn completes;
  - a new ask waits, then runs on the new daemon;
  - an interrupt reaches the draining daemon;
  - the drain deadline;
  - a v2 daemon stub → `stop`;
  - a newer-protocol stub → cold run;
  - e2e: rebuild the binary with a different version string mid-reply; the reply completes and the next ask is served by a new daemon pid.
- **Verify:** `make check`, plus `go test -race ./internal/daemon/...`.

## T7 Socket fallback and `doctor` (offline tier)

- **Files:**
  - `internal/daemon/socket.go`: a preferred path longer than 100 bytes falls back to `/tmp/cli-agent-<uid>/daemon.sock`, with the same ownership and mode checks.
  - `internal/doctor/` (new): `Check{Name, Status, Detail, Hint}`, the runner and the report (text and `--json`).
  - `internal/cli/doctor_cmd.go` (new).
  - `shell/cli-agent.zsh`: export `CLI_AGENT_PLUGIN_VERSION`.
  - Tests.
- **Checks:**
  - binary and version;
  - config parses;
  - plugin loaded and the same protocol;
  - daemon reachable and same build (probe only);
  - socket path (preferred or fallback, and why);
  - key conflicts, which report `skip` until T8.
- **Behaviour:** exit status 1 on any FAIL. The verdict names the first failure and its hint.
- **Tests:**
  - the fallback path and its checks;
  - each check passing and failing with fakes;
  - text and JSON output;
  - e2e: `cli-agent doctor` in the pty shows PASS lines;
  - the e2e that found the bug: a long `XDG_RUNTIME_DIR` now gets warm replies.
- **Verify:** `make check`.

## T8 Key conflicts

- **Files:**
  - `internal/keymap/` (new): chords; the zsh-notation parser (from `CLI_AGENT_KEYS`); the parser for `ghostty +list-keybinds` output (skipping `unconsumed:`); the macOS `symbolichotkeys` decoder (enabled entries only); the diff; the conflict signature; the report.
  - The daemon's daily scan writes `keymap.json`. `warm` asks the daemon for a scan when the cache is older than a day.
  - The doctor check.
  - `shell/cli-agent.zsh`: on toggle-on, read the cache's signature; if it differs from the last one warned about, print one dim line and record the signature.
- **Behaviour:** as spec §5.1. Nothing runs at shell start-up.
- **Tests:**
  - parsers on recorded sample outputs (capture `ghostty +list-keybinds` here; build a synthetic `defaults export com.apple.symbolichotkeys` sample with Ctrl+Space enabled and disabled);
  - the diff and the signature;
  - zsh: the warning shows once per new signature;
  - the start-up budget is unchanged.
- **Verify:** `make check`, and run `cli-agent doctor` on this machine.

## T9 `doctor --login` and `--full`

- **Files:** `internal/doctor/` (backend checks); a backend-optional `LoginChecker` interface (Claude: `claude auth status`, parsing its exit status and output); tests.
- **Behaviour:**
  - `--login` checks each installed backend.
  - `--full` runs one real turn through the daemon (`Reply with exactly: pong`) and reports its time.
- **Tests:**
  - the login checker with fake commands (logged in, logged out, missing);
  - `--full` with the fake claude.
- **Verify:** `make check`; `cli-agent doctor --login --full` here.

## T10 Cold-cache note

- **Files:**
  - `internal/backend/claude/claude.go`: the `result` usage becomes `event.Usage`.
  - `internal/render/render.go`: the dim note.
  - `internal/config`: `render.cold_cache_note` (default 2000, 0 = off).
  - Tests.
- **Tests:**
  - parser on the fixtures (cache fields already recorded);
  - renderer: note shown above the threshold when writes exceed reads; not shown otherwise, and never in non-TTY output.
- **Verify:** `make check`.

## T11 herdr

- **First step:** find herdr's documented agent-report interface (its README or docs, `herdr --help`). If there isn't one, stop and report back.
- **Files:** `internal/herdr/` (new; a 1 s time limit, errors ignored) and the hooks in `ask`.
- **Behaviour:** as spec §8 and §12.19.
- **Tests:** a fake herdr binary records calls: working, then idle; idle on Ctrl+C or error; nothing without `HERDR_PANE_ID`.
- **Verify:** `make check`.

## T12 CI

- **Files:** `.github/workflows/ci.yml`.
- **What it runs:**
  - ubuntu-latest and macos-latest: install zsh (Linux) and Go from `go.mod`, then `make check` with `CLI_AGENT_STARTUP_BUDGET_MS=50`;
  - windows-latest: `go vet ./...` and `go test ./...`.
  - Fix small Windows test failures; skip larger ones with a reason.
- **Verify:** push the branch and watch the run (needs the user's OK to push).

## Final review

One fresh opus reviewer looks at the whole branch against the spec and this plan: correctness first, then whether the tests pin the behaviour, then simplicity. Findings are verified against the code before fixing.

## Deliberately left out

- Soft interrupt.
- Key-conflict adapters for other terminals.
- A memory figure per process.
- Windows named pipes (M2).
- The private backend: built on its private branch from its own plan, after T1–T4 have landed.
