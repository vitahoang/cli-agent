#!/usr/bin/env zsh
# Test suite for the claude-agent oh-my-zsh plugin. Run: zsh tests/run.zsh
emulate -L zsh
setopt pipe_fail

PLUGIN_DIR=${0:A:h:h}
TMP=$(mktemp -d)
trap 'rm -rf $TMP' EXIT

export XDG_STATE_HOME=$TMP/state
export STUB_LOG=$TMP/claude-args.log
export STUB_OUT=$TMP/stream.jsonl
mkdir -p $TMP/stubbin $TMP/projA $TMP/projB

# Stub `claude`: logs one arg per line (calls separated by ---), replays $STUB_OUT.
cat > $TMP/stubbin/claude <<'EOF'
#!/usr/bin/env bash
{ printf '%s\n' "$@"; echo ---; } >> "$STUB_LOG"
cat "$STUB_OUT"
exit "${STUB_EXIT:-0}"
EOF
chmod +x $TMP/stubbin/claude
export PATH=$TMP/stubbin:$PLUGIN_DIR/bin:$PATH

cat > $STUB_OUT <<'EOF'
{"type":"system","subtype":"init","session_id":"x"}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"Hel"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"lo"}}}
{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls -la"}}]}}
{"type":"result","subtype":"success","is_error":false,"result":"Hello","permission_denials":[{"tool_name":"Write"}]}
EOF

PASS=0 FAIL=0
check() { # check <name> <condition-command...>
  local name=$1; shift
  if "$@"; then (( PASS++ )); print -- "ok   $name"
  else (( FAIL++ )); print -- "FAIL $name"; fi
}
last_call() { awk 'BEGIN{RS="---\n"} {c=$0} END{printf "%s", c}' $STUB_LOG; }
has_arg() { last_call | grep -qxF -- "$1"; }
reset_log() { : > $STUB_LOG; }

# ---- bin/claude-agent ----------------------------------------------------
cd $TMP/projA
reset_log
out=$(claude-agent ask --mode manual -- "list files" 2>&1)
check "ask streams text deltas" eval '[[ $out == *Hello* ]]'
check "ask shows tool use line" eval '[[ $out == *"Bash"*"ls -la"* ]]'
check "ask reports permission denials" eval '[[ $out == *denied* ]]'
check "ask uses print + stream-json" eval 'has_arg -p && has_arg stream-json && has_arg --include-partial-messages'
check "ask passes permission mode" eval 'has_arg --permission-mode && has_arg manual'
check "ask never prompts inline" eval 'has_arg --permission-prompts && has_arg none'
check "ask sends the message" eval 'has_arg "list files"'
check "first ask creates session id" eval 'has_arg --session-id'
sidA=$(claude-agent session)
check "session id stored for folder" eval '[[ $sidA == ????????-????-????-????-???????????? ]]'

reset_log
claude-agent ask --mode acceptEdits -- "again" >/dev/null 2>&1
check "second ask resumes same session" eval 'has_arg --resume && has_arg $sidA && ! has_arg --session-id'
check "mode flag follows argument" eval 'has_arg acceptEdits'

cd $TMP/projB
check "other folder has no session" eval '[[ -z $(claude-agent session) ]]'
cd $TMP/projA
claude-agent reset >/dev/null
check "reset forgets folder session" eval '[[ -z $(claude-agent session) ]]'

STUB_EXIT=1 claude-agent ask --mode manual -- "boom" >/dev/null 2>&1 || true
check "failed first ask does not store session" eval '[[ -z $(claude-agent session) ]]'

check "rejects unknown mode" eval '! claude-agent ask --mode bogus -- hi >/dev/null 2>&1'

# ---- plugin functions ----------------------------------------------------
source $PLUGIN_DIR/claude-agent.plugin.zsh
check "cycle manual->acceptEdits" eval '[[ $(claude_agent_next_mode manual) == acceptEdits ]]'
check "cycle acceptEdits->plan"   eval '[[ $(claude_agent_next_mode acceptEdits) == plan ]]'
check "cycle plan->auto"          eval '[[ $(claude_agent_next_mode plan) == auto ]]'
check "cycle auto->manual"        eval '[[ $(claude_agent_next_mode auto) == manual ]]'
check "default mode is manual"    eval '[[ $CLAUDE_AGENT_MODE == manual ]]'

cmd=$(claude_agent_command plan "what's \$HOME; rm -rf *")
check "command quotes message safely" eval '[[ $cmd == " claude-agent ask --mode plan -- "* ]]'
check "quoted message round-trips" eval 'eval "set -- ${cmd# claude-agent ask --mode plan -- }"; [[ $1 == "what'"'"'s \$HOME; rm -rf *" ]]'
check "/new maps to reset" eval '[[ $(claude_agent_command manual /new) == " claude-agent reset" ]]'
check "blank line maps to nothing" eval '[[ -z $(claude_agent_command manual "   ") ]]'
check "plugin puts bin on PATH" eval '[[ $(whence -p claude-agent) == $PLUGIN_DIR/bin/claude-agent ]]'

print -- "\n$PASS passed, $FAIL failed"
(( FAIL == 0 ))
