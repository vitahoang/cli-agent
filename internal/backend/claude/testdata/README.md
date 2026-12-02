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

## Permission-mode control fixture (W2 review)

`warm_setmode_error.jsonl`: Claude Code 2.1.334, empty cwd, no model call
(control requests never reach the API). Hook output trimmed, ids scrubbed.

    claude -p --input-format stream-json --output-format stream-json --verbose \
      --permission-mode manual --permission-prompts none

stdin lines, in order:
`{"type":"control_request","request_id":"x","request":{"subtype":"set_permission_mode","mode":"bypassPermissions"}}`,
the same with `"request_id":"y"` and `"mode":"bogus"`, then `"request_id":"z"`
with `"mode":"plan"`; stdin then closed (the process exits 0).
A refused change is a `control_response` whose `response.subtype` is
`"error"`, with `response.error` (message) and `response.error_code`
(`bypass_not_launched`: bypassPermissions needs the process to be *launched*
with it; `invalid_mode`). A success echoes the mode and is followed by a
`system/status` line carrying `permissionMode`. (Not shown: `"mode":"manual"`
is accepted and reported back as `"default"`.)
