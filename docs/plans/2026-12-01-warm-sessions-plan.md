# Warm sessions plan

Spec: [§11 Warm sessions](../specs/2026-12-01-cli-agent-design.md#11-warm-sessions-added-2026-12-01-after-milestone-1). Same rules as M1: TDD, green `make check` per task, one commit per task, review after each group.

## W1 Backend warm protocol (Claude)
- Files: `internal/backend/backend.go` (optional interface `Warmer`), `internal/backend/claude/warm.go` + tests, new fixture `testdata/warm_two_turns.jsonl`, `testdata/warm_interrupt.jsonl` (recorded from a real warm process; scrubbed).
- `Warmer`: `WarmCommand(req) (Invocation, error)` (argv with `--input-format stream-json`, model/mcp options), `EncodeTurn(prompt) []byte`, `EncodeSetMode(mode) []byte`, `EncodeInterrupt() []byte`, `ParseTurn(r *bufio.Reader, out) error` (reads one turn: returns after the turn's terminal event; control_responses ignored; interrupted turn → `Error{Kind: ErrInterrupted}`).
- Tests: argv; encodings are valid JSON lines; ParseTurn over the two-turn fixture yields two complete event sequences from one reader; interrupt fixture → ErrInterrupted.

## W2 Daemon core
- Files: `internal/daemon/{server,proto,manager}.go` + tests.
- JSON-lines protocol over a unix socket: requests `warm`, `ask` (streams events back, ends with an `end` frame carrying the exit status), `interrupt`, `status`, `stop`. Peer-uid check.
- Manager: key = session key; spawn warm process (resume stored id or preset a new one), set mode via control when it differs, one turn at a time, idle reaper (injectable clock), drop dead processes, exit when empty after the idle period.
- Tests with a fake warm backend (TestMain re-exec that speaks stream-json): two asks reuse one process (spawn count 1); mode change sends set_permission_mode; idle reaper kills after timeout; dead process replaced; concurrent ask on the same key refused; peer-uid check rejects (unit-tested via an injectable check).

## W3 Client side
- Files: `internal/cli/ask.go`, `internal/daemon/client.go`, `internal/cli/warm_cmd.go`, `internal/cli/daemon_cmd.go` + tests.
- `ask`: connect (spawn `cli-agent daemon` detached with flock-guarded start if absent, wait ≤1 s for the socket), stream events into the existing renderer/status line, Ctrl+C → `interrupt` (2 s → daemon kills the process); on any daemon failure fall back to the cold path with the dim notice. Exit codes unchanged.
- `cli-agent warm [--backend B] [--mode M]` (returns immediately after the daemon accepted), `cli-agent daemon [status|stop]`.
- Config keys `daemon.idle_minutes`, `backends.claude.mcp`, `backends.claude.model`.
- Tests: ask via daemon (fake backend) reuses the warm process across two asks; fallback when the socket path is unusable; Ctrl+C via daemon; warm returns fast.

## W4 Shell + end-to-end
- `shell/cli-agent.zsh`: on toggle-on run `"$bin" warm --backend B --mode M` fully detached (`&!`, output to /dev/null); still no spawn at source. zsh test: toggle-on calls `warm` once per backend/mode; startup budget unchanged.
- E2E (real Claude, manual): time-to-first-text for message 1 (after a 5 s pause post-toggle) and message 2 both ≈ model time; `cli-agent daemon status` lists the warm process; it disappears after the idle timeout (test with `daemon.idle_minutes = 1`).

Out of scope: Windows named pipes (M2), warm support for other backends (M3).
