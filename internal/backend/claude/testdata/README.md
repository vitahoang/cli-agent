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
