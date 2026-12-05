#!/usr/bin/env zsh
# Opt-in smoke test against the REAL Claude Code (uses your login and a little
# of your quota): `make e2e-real`. It checks that a pre-warmed question comes
# back fast, that follow-ups stay on one claude process, and that two tabs
# with different environments each see their own in Bash commands while
# manual mode still refuses them. It uses a throw-
# away project folder, its own daemon and its own session store; only HOME
# (where Claude Code keeps its login) is shared with you.
emulate -R zsh
zmodload zsh/datetime
typeset -g ROOT=${0:A:h:h:h}
command -v claude >/dev/null || { print -u2 "e2e-real: claude not installed"; exit 1 }

typeset -g TMP=$(mktemp -d /tmp/cae-real.XXXXXX)
mkdir -p $TMP/proj $TMP/run
( cd $ROOT && go build -o $TMP/cli-agent ./cmd/cli-agent ) || exit 1
export XDG_RUNTIME_DIR=$TMP/run XDG_STATE_HOME=$TMP/state
unset CLI_AGENT_NO_DAEMON CLI_AGENT_NO_WARM
trap '$TMP/cli-agent daemon stop >/dev/null 2>&1; rm -rf -- $TMP' EXIT
cd $TMP/proj

integer fail=0
typeset -F t
ask() { # ask <message>: REPLY = output, t = seconds
  local s=$EPOCHREALTIME
  REPLY=$(print -r -- "$1" | $TMP/cli-agent ask --stdin --backend claude --mode plan 2>&1)
  t=$(( EPOCHREALTIME - s ))
}
check() { # check <name> <condition-status> <detail>
  if (( $2 == 0 )); then print -r -- "ok   $1 ($3)"; else print -r -- "FAIL $1 ($3)"; fail=1; fi
}

$TMP/cli-agent warm --backend claude --mode plan
local -F deadline=$(( EPOCHREALTIME + 30 ))
until $TMP/cli-agent daemon status 2>/dev/null | grep -q 'claude .*idle' || (( EPOCHREALTIME > deadline )); do sleep 0.2; done
sleep 5   # let claude finish connecting (MCP servers, first API handshake)

ask "Reply with exactly the word: pong"
[[ $REPLY == *pong* ]]; check first_reply $? "$(printf %.2f $t)s: ${REPLY//$'\n'/ }"
(( t < 8 )); check first_reply_fast $? "$(printf %.2f $t)s, budget 8s"

ask "Reply with exactly the word: ping"
[[ $REPLY == *ping* ]]; check follow_up_reply $? "$(printf %.2f $t)s: ${REPLY//$'\n'/ }"
(( t < 8 )); check follow_up_fast $? "$(printf %.2f $t)s, budget 8s"

local rows=$($TMP/cli-agent daemon status | grep -c '^claude ')
(( rows == 1 )); check one_process $? "$rows claude process(es)"

# Per-tab environment (main session): two "tabs" with different values on the
# one process, each Bash command sees its own; manual mode still refuses.
tabask() { # tabask <tab id> <value> <mode> <message>
  local s=$EPOCHREALTIME
  REPLY=$(print -r -- "$4" | CLI_AGENT_TAB=$1 E2E_TAB_PROBE=$2 $TMP/cli-agent ask --stdin --backend claude --mode $3 2>&1)
  t=$(( EPOCHREALTIME - s ))
}
local probe='Use the Bash tool to run exactly this command: printf "%s" "probe-$E2E_TAB_PROBE" -- then reply with only its output.'
tabask 1:/dev/e2e-a alpha auto "$probe"
[[ $REPLY == *probe-alpha* ]]; check tab_env_a $? "${REPLY//$'\n'/ }"
tabask 2:/dev/e2e-b beta auto "$probe"
[[ $REPLY == *probe-beta* ]]; check tab_env_b $? "${REPLY//$'\n'/ }"
rows=$($TMP/cli-agent daemon status | grep -c '^claude ')
(( rows == 1 )); check tab_env_one_process $? "$rows claude process(es)"
tabask 1:/dev/e2e-a alpha manual 'Use the Bash tool to run exactly this command: touch '$TMP/manual-ran' -- then say done.'
[[ ! -e $TMP/manual-ran && $REPLY == *denied* ]]; check manual_still_refused $? "${REPLY//$'\n'/ }"
exit $fail
