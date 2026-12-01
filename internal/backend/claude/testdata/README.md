# Claude fixtures

Recorded from the real CLI, Claude Code 2.1.333, then scrubbed (home paths
replaced with `/home/user`, private data removed; session ids kept).

Command used for `text.jsonl` and `tool_denied.jsonl`:

    claude -p --output-format stream-json --verbose --include-partial-messages \
      --permission-prompts none --permission-mode manual --session-id <uuid> -- "<prompt>"

- `text.jsonl`: plain reply "hello from claude".
- `tool_denied.jsonl`: the model tries to Write a file; manual mode denies it
  (`system/permission_denied` plus `result.permission_denials`).
- `error.jsonl`: same command with `--resume 00000000-0000-4000-8000-000000000000`
  instead of `--session-id`. The CLI exited 1 and printed the same message on stderr.
