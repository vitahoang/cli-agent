# Claude fixtures

Recorded from the real CLI, Claude Code 2.1.333, with cwd `/tmp/project`.
Only the hook, init and rate-limit events were reduced (fields trimmed);
everything else is as emitted. Session ids kept.

Record command (the prompt is piped on stdin, as the adapter does):

    echo "<prompt>" | claude -p --output-format stream-json --verbose --include-partial-messages \
      --permission-prompts none --permission-mode manual --session-id <uuid>

- `text.jsonl`: plain reply "hello from claude".
- `tool_denied.jsonl`: the model tries to Write a file; manual mode denies it
  (`system/permission_denied` plus `result.permission_denials`).
- `error.jsonl`: same command with `--resume 00000000-0000-4000-8000-000000000000`
  instead of `--session-id`. The CLI exited 1 and printed the same message on stderr.

## Warm process fixtures (W1)

Recorded from one long-lived process per file, Claude Code 2.1.333, cwd
`/tmp/project`, stdout only. Hook, init and rate-limit events were reduced and
private data scrubbed; everything else is as emitted.

Record command (stdin stays open; JSON lines are written to it as described):

    claude -p --input-format stream-json --output-format stream-json --verbose \
      --include-partial-messages --permission-mode manual --permission-prompts none \
      --session-id <uuid>

- `warm_two_turns.jsonl`: stdin lines, in order:
  `{"type":"user","message":{"role":"user","content":"remember the word plum..."}}`,
  after its result
  `{"type":"control_request","request_id":"m1","request":{"subtype":"set_permission_mode","mode":"acceptEdits"}}`,
  then `{"type":"user","message":{"role":"user","content":"which word?"}}`.
  Output: turn 1 ("Got it: plum.") and its result, a `control_response`, a
  `system/status`, then turn 2 (own `system/init`, text "Plum") and its result.
- `warm_interrupt.jsonl`: one user turn, interrupted mid-text with
  `{"type":"control_request","request_id":"i1","request":{"subtype":"interrupt"}}`.
  Output ends with a `control_response`, a synthetic `user` event and a
  `result` with subtype `error_during_execution`, `is_error: true`,
  `errors: ["[ede_diagnostic] result_type=user ..."]`.
