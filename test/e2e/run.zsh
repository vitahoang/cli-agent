#!/usr/bin/env zsh
# End-to-end tests: the real zsh and bash plugins, the real `cli-agent` binary
# and its real daemon, driven through a pseudo-terminal like a user at a
# terminal.
# Only `claude` is fake (test/e2e/fakeclaude), so no account or network is
# needed. These cover what unit tests cannot: that the pieces work together.
#
#   zsh test/e2e/run.zsh            run every test
#   zsh test/e2e/run.zsh PATTERN    run tests whose name matches *PATTERN*
#
# Each test gets its own HOME, XDG dirs and daemon, so nothing touches the
# user's real sessions or daemon.
emulate -R zsh
typeset -g ROOT=${0:A:h:h:h}
source $ROOT/shell/test/pty.zsh

# A short base path: a unix socket path must fit in ~104 bytes. Resolved
# (:A), since on macOS /tmp is a link to /private/tmp and the binary reports
# real paths.
typeset -g TMP=$(mktemp -d /tmp/cae.XXXXXX); TMP=${TMP:A}
trap 't_teardown 2>/dev/null; zpty -d Z 2>/dev/null; zpty -d Z2 2>/dev/null; [[ -n ${E2E_KEEP-} ]] && print -u2 "e2e: kept $TMP" || rm -rf -- $TMP' EXIT
mkdir -p $TMP/bin
( cd $ROOT && go build -o $TMP/bin/cli-agent ./cmd/cli-agent && go build -o $TMP/bin/claude ./test/e2e/fakeclaude ) ||
  { print -u2 "e2e: build failed"; exit 1 }

typeset -g DIR="" MARK='✦ claude [manual] ❯'
typeset -ga T_ENV
integer -g NSTART=0

# t_start [extra env assignments...]: a fresh interactive zsh with the plugin,
# in an empty project folder. The fake claude takes FAKE_STARTUP (default
# 1.5s) to start, like Claude Code connecting its MCP servers.
t_start() {
  zpty -d Z 2>/dev/null
  DIR=$TMP/t$(( ++NSTART )); mkdir -p $DIR/proj $DIR/run
  OUT="" RAW=""
  cat > $DIR/.zshrc <<EOF
PS1='PROMPT> '
HISTFILE=$DIR/zhist HISTSIZE=100 SAVEHIST=100
source ${(q)ROOT}/cli-agent.plugin.zsh
cd ${(q)DIR}/proj
EOF
  T_ENV=(HOME=$DIR ZDOTDIR=$DIR XDG_RUNTIME_DIR=$DIR/run XDG_STATE_HOME=$DIR/state
    XDG_CONFIG_HOME=$DIR/config CLI_AGENT_BIN=$TMP/bin/cli-agent
    PATH=$TMP/bin:/usr/local/bin:/usr/bin:/bin TERM=xterm-256color LC_ALL=C.UTF-8
    FAKE_SPAWN_LOG=$DIR/spawn.log FAKE_READY_LOG=$DIR/ready.log FAKE_STDIN_LOG=$DIR/stdin.log FAKE_STARTUP=1.5s
    "$@")
  local a; for a in $T_ENV; do local -x "$a"; done
  local -x CLI_AGENT_NO_DAEMON CLI_AGENT_NO_WARM TMUX TMUX_PANE
  unset CLI_AGENT_NO_DAEMON CLI_AGENT_NO_WARM TMUX TMUX_PANE
  for a in "$@"; do local -x "$a"; done
  zpty Z zsh -d -i
  t_expect 'PROMPT> ' || { REASON="shell did not start: $REASON"; return 1 }
}

# Stop this test's daemon (and with it every warm claude process).
t_teardown() {
  zpty -d Z2 2>/dev/null
  [[ -n $DIR && -d $DIR/run ]] && env $T_ENV $TMP/bin/cli-agent daemon stop >/dev/null 2>&1
  return 0
}

# t_have_bash: the bash the bash tests use, in REPLY. T_BASH picks it, as in
# the bash suite (macOS ships 3.2, which the plugin refuses).
t_have_bash() {
  local bash=${T_BASH:-bash}
  command -v $bash >/dev/null 2>&1 &&
    $bash -c '(( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) ))' || return 1
  REPLY=$bash
}

# t_start_bash [extra env assignments...]: the same, with the real bash plugin.
t_start_bash() {
  local bash=$REPLY
  zpty -d Z 2>/dev/null
  DIR=$TMP/t$(( ++NSTART )); mkdir -p $DIR/proj $DIR/run
  OUT="" RAW=""
  cat > $DIR/.bashrc <<EOF
PS1='PROMPT> '
HISTFILE=$DIR/bhist HISTSIZE=100
source ${(q)ROOT}/cli-agent.plugin.bash
cd ${(q)DIR}/proj
EOF
  T_ENV=(HOME=$DIR XDG_RUNTIME_DIR=$DIR/run XDG_STATE_HOME=$DIR/state
    XDG_CONFIG_HOME=$DIR/config CLI_AGENT_BIN=$TMP/bin/cli-agent
    PATH=$TMP/bin:/usr/local/bin:/usr/bin:/bin TERM=xterm-256color LC_ALL=C.UTF-8
    FAKE_SPAWN_LOG=$DIR/spawn.log FAKE_READY_LOG=$DIR/ready.log FAKE_STDIN_LOG=$DIR/stdin.log FAKE_STARTUP=1.5s
    "$@")
  local a; for a in $T_ENV; do local -x "$a"; done
  local -x CLI_AGENT_NO_DAEMON CLI_AGENT_NO_WARM TMUX TMUX_PANE
  unset CLI_AGENT_NO_DAEMON CLI_AGENT_NO_WARM TMUX TMUX_PANE
  for a in "$@"; do local -x "$a"; done
  zpty Z $bash --rcfile $DIR/.bashrc -i
  t_expect 'PROMPT> ' || { REASON="shell did not start: $REASON"; return 1 }
}

# cli <args...>: run the real binary with this test's environment.
cli() { REPLY=$(cd $DIR/proj && env $T_ENV $TMP/bin/cli-agent "$@" 2>&1) }

lines() { local -a l; [[ -s $1 ]] && l=(${(f)"$(<$1)"}); REPLY=$#l }
spawns() { lines $DIR/spawn.log }

# wait_until <seconds> <what> <command...>: poll until the command succeeds.
wait_until() {
  local secs=$1 what=$2; shift 2
  local deadline=$(( EPOCHREALTIME + secs ))
  while (( EPOCHREALTIME < deadline )); do "$@" && return 0; t_nap 5; done
  "$@" || { REASON="timed out after ${secs}s waiting for $what${REASON:+ ($REASON)}"; return 1 }
}

_ready() { lines $DIR/ready.log; (( REPLY >= $1 )) }
# warm_ready [n]: n (default 1) claude processes have finished starting up.
warm_ready() { wait_until 6 "${1:-1} claude process(es) to finish starting" _ready ${1:-1} }

# ask <message> <expected reply> [max seconds]: send a message in agent mode
# and wait for the reply; ELAPSED holds the seconds it took.
typeset -gF ELAPSED
ask() {
  local s=$EPOCHREALTIME
  t_line "$1"
  t_expect "$2" ${3-} || return 1
  ELAPSED=$(( EPOCHREALTIME - s ))
  t_expect "PROMPT> " || return 1
}

# turn_waiting: some turn of this test is in the "waiting" state (queued
# behind another tab's turn, or on the conversation lock).
turn_waiting() { grep -qs '"state" *: *"waiting"' $DIR/run/cli-agent/turns/*/status.json(N) }

pid_alive() { kill -0 $1 2>/dev/null }

# on <pty> <command...>: run a pty helper (t_line, t_expect, ...) against
# another shell, with that shell's own output buffer. Z is the main one.
typeset -gA PTY_OUT
on() {
  local -a keep=($PTY "$OUT")
  PTY=$1 OUT=${PTY_OUT[$1]-}; shift
  "$@"; local st=$?
  PTY_OUT[$PTY]=$OUT; PTY=$keep[1] OUT=$keep[2]
  return st
}

# second_shell: another tab (zpty Z2) with this test's environment, in the
# same project folder.
second_shell() {
  PTY_OUT[Z2]=""
  zpty Z2 env $T_ENV zsh -d -i
  on Z2 t_expect 'PROMPT> '
}

# =================================================================================
# Tests
# =================================================================================

# Ctrl+Space starts claude in the background; questions then skip the
# start-up and keep talking to the same process.
test_warm_reply_is_fast_and_reuses_one_process() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask hello "ECHO 1: hello" || return 1
  (( ELAPSED < 1.0 )) || { REASON="first reply took ${ELAPSED}s; claude start-up (1.5s) was not hidden"; return 1 }
  ask "and again" "ECHO 2: and again" || return 1
  (( ELAPSED < 1.0 )) || { REASON="second reply took ${ELAPSED}s"; return 1 }
  spawns; is "$REPLY" 1 "claude processes started" || return 1
}

# Without warming, the first question pays the start-up but still works.
test_first_question_without_prewarm() {
  t_start CLI_AGENT_NO_WARM=1 || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  ask hello "ECHO 1: hello" 6 || return 1
  ask again "ECHO 2: again" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
}

# The failed command right before the question reaches claude as context.
test_last_command_reaches_claude() {
  t_start || return 1
  t_line '(exit 3)'; t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  ask why "ECHO 1: why LOC<$DIR/proj. " 6 || return 1
  contains "$BEFORE" '$ (exit 3)  (exit 3)>' "context" || return 1
}

# The bash plugin, end to end: Enter sends the line to claude, the reply
# streams, and $? is still the last command's status afterwards.
test_bash_enter_sends_and_keeps_the_status() {
  if ! t_have_bash; then
    print -- "     (no bash >= 4.4 at ${T_BASH:-bash}, skipped)"
    return 0
  fi
  t_start_bash || return 1
  t_line '(exit 3)'; t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  ask hello "ECHO 1: hello" 8 || return 1
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  t_line 'echo ST=$?'; t_expect 'ST=3' || return 1
}

# `cli-agent daemon status` shows the one warm process for this folder.
test_daemon_status_shows_one_process() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  t_send $K_TOGGLE; t_sync || return 1
  t_line "cli-agent daemon status"
  t_sync || return 1
  contains "$BEFORE" "daemon running (pid " || return 1
  local -a rows=(${(M)${(f)BEFORE}:#claude *})
  is "$#rows" 1 "claude rows in: $BEFORE" || return 1
  contains "$rows[1]" "manual" || return 1
}

# Toggling agent mode over and over prints no job-control noise ("[1] done")
# and never starts a second claude process.
test_toggle_repeatedly_is_quiet() {
  t_start || return 1
  local i
  for i in {1..6}; do t_send $K_TOGGLE; t_nap 20; done
  warm_ready || return 1     # six toggles: agent mode is off again
  t_sync || return 1
  _t_clean $RAW
  lacks "$REPLY" "[1]" "job notice" || return 1
  lacks "$REPLY" "done" "job notice" || return 1
  lacks "$REPLY" "cli-agent:" "error output" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
}

# Closing the terminal tab (SIGHUP to the shell, pty gone) leaves the daemon
# and its warm claude running; a new tab carries on the same conversation.
test_daemon_survives_closed_tab() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask hello "ECHO 1: hello" || return 1
  cli daemon status
  local dpid=${${REPLY#*\(pid }%%\)*}
  local cpid=${${(M)${(f)REPLY}:#claude *}[1]}; cpid=${${(z)cpid}[6]}
  [[ $dpid == <-> && $cpid == <-> ]] || { REASON="cannot read pids from: $REPLY"; return 1 }
  t_line '!print SHELLPID=$$'; t_expect "SHELLPID=" || return 1
  t_expect "PROMPT> " || return 1
  local spid=${${BEFORE%%[^0-9]*}}
  [[ $spid == <-> ]] && kill -HUP $spid
  zpty -d Z
  t_nap 50
  pid_alive $dpid || { REASON="daemon $dpid died with the tab"; return 1 }
  pid_alive $cpid || { REASON="claude $cpid died with the tab"; return 1 }
  # a new tab, same folder: the same process, the conversation continues
  OUT="" RAW=""
  zpty Z env $T_ENV zsh -d -i
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  ask "still there?" "ECHO 2: still there?" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
}

# /new starts a fresh conversation, pre-warmed so it is fast too.
test_slash_new_starts_fresh_warm_conversation() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask hello "ECHO 1: hello" || return 1
  t_line /new; t_expect "new conversation" || return 1
  wait_until 6 "a second claude process" eval 'spawns; (( REPLY == 2 ))' || return 1
  warm_ready 2 || return 1
  ask fresh "ECHO 1: fresh" || return 1
  (( ELAPSED < 1.0 )) || { REASON="reply after /new took ${ELAPSED}s"; return 1 }
  local -a ids=(${(f)"$(grep -o -- '"--session-id","[^"]*"' $DIR/spawn.log)"})
  (( $#ids == 2 )) && [[ $ids[1] != $ids[2] ]] || { REASON="session ids: $ids"; return 1 }
}

# /resume lists the conversations; /resume 2 switches to the first one (the
# list is newest first), warms it, and the follow-up continues it.
test_slash_resume_continues_first_conversation() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask hello "ECHO 1: hello" || return 1
  t_line /new; t_expect "new conversation" || return 1
  warm_ready 2 || return 1
  ask second "ECHO 1: second" || return 1
  t_line /resume; t_expect "2  " || return 1
  t_expect "hello" || return 1
  t_expect "PROMPT> " || return 1
  t_line "/resume 2"; t_expect "resumed: hello" || return 1
  wait_until 6 "a third claude process" eval 'spawns; (( REPLY == 3 ))' || return 1
  warm_ready 3 || return 1
  ask again "ECHO 1: again" || return 1
  local -a ids=(${(f)"$(grep -o -- '"--session-id","[^"]*"' $DIR/spawn.log)"})
  local first=${${(s:,:)ids[1]}[2]}
  local -a res=(${(f)"$(grep -o -- '"--resume","[^"]*"' $DIR/spawn.log)"})
  (( $#res == 1 )) && [[ $res[1] == '"--resume",'$first ]] || { REASON="ids: $ids; resumes: $res"; return 1 }
  spawns; is "$REPLY" 3 "claude processes started" || return 1
}

# Shift+Tab changes the permission mode on the running process, no restart.
test_shift_tab_changes_mode_in_place() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  t_send $K_STAB; t_expect "acceptEdits] ❯" || return 1
  ask edit "ECHO 1: edit" || return 1
  grep -q '"set_permission_mode","mode":"acceptEdits"' $DIR/stdin.log ||
    grep -q '"mode":"acceptEdits","subtype":"set_permission_mode"' $DIR/stdin.log ||
    { REASON="no set_permission_mode acceptEdits in: $(<$DIR/stdin.log)"; return 1 }
  spawns; is "$REPLY" 1 "claude processes started" || return 1
}

# Ctrl+C stops a reply; the process survives for the next question.
test_ctrl_c_interrupts_and_process_survives() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  t_line "slow please"
  wait_until 3 "the turn to reach claude" grep -qs 'slow please' $DIR/stdin.log || return 1
  t_nap 20
  t_send $K_CTRLC
  t_expect "interrupted" || return 1
  t_expect "PROMPT> " || return 1
  grep -q '"interrupt"' $DIR/stdin.log || { REASON="no interrupt request sent"; return 1 }
  ask after "ECHO 2: after" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
}

# Two tabs, one folder: a question asked while the other tab's reply is
# still streaming waits its turn (status line, no "busy" error) and is
# answered right after it, by the same claude process.
test_second_tab_waits_its_turn() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  t_line "drip please"
  t_expect "DRIP line 01" || return 1
  second_shell || return 1
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "$MARK" || return 1
  on Z2 t_line "second"
  # watched, the second tab shows the in-stream wait (attach draws it from
  # the turn's status file; it is not in stored output)
  on Z2 t_expect "waiting for another tab" 6 || return 1
  wait_until 5 "the second turn to wait" turn_waiting || return 1
  ! grep -qsF '\nsecond"' $DIR/stdin.log || { REASON="the second question reached claude while the first streamed"; return 1 }
  on Z2 t_expect "ECHO 2: second" 15 || return 1
  on Z2 t_expect "PROMPT> " || return 1
  _t_clean $PTY_OUT[Z2]$RAW
  lacks "$REPLY" "busy" "busy error" || return 1
  # the first reply had ended by then
  t_expect "DRIP line 30" 1 || return 1
  t_expect "PROMPT> " 1 || return 1
  lacks "$BEFORE" "✗" "first reply" || return 1
  local -a order=(${(f)"$(grep -oF -e 'drip please' -e '\nsecond"' $DIR/stdin.log)"})
  is "${(j:,:)order}" 'drip please,\nsecond"' "turn order in stdin.log" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
}

# A runtime dir so long that its socket path is over the OS limit (~104
# bytes) used to break the daemon silently ("connect: invalid argument"):
# every question went the cold way. Now the socket falls back to
# /tmp/cli-agent-<uid>/ and replies stay warm. (The fallback path is the same
# for every user-owned daemon, so this test stops its daemon at the end.)
test_long_runtime_dir_still_gets_warm_replies() {
  local long=$TMP/t$(( NSTART + 1 ))/run/$(printf 'x%.0s' {1..100})
  mkdir -p $long
  t_start XDG_RUNTIME_DIR=$long || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask hello "ECHO 1: hello" || return 1
  (( ELAPSED < 1.0 )) || { REASON="reply took ${ELAPSED}s: fell back to the cold path"; return 1 }
  ask again "ECHO 2: again" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
  [[ -S /tmp/cli-agent-$UID/daemon.sock ]] || { REASON="no daemon socket at the fallback path"; return 1 }
  cli doctor
  contains "$REPLY" "fallback /tmp/cli-agent-$UID/daemon.sock" "doctor socket line" || return 1
  contains "$REPLY" "PASS  daemon" "doctor daemon line" || return 1
}

# `cli-agent doctor` in the shell with the plugin: PASS lines, and a daemon
# that is not running is only a warning (doctor never starts it).
test_doctor_in_the_shell() {
  t_start CLI_AGENT_NO_WARM=1 || return 1
  t_line "cli-agent doctor; echo EXIT=\$?"
  t_expect "EXIT=0" || return 1
  contains "$BEFORE" "PASS  binary" || return 1
  contains "$BEFORE" "PASS  shell plugin" || return 1
  contains "$BEFORE" "WARN  daemon" || return 1
  contains "$BEFORE" "PASS  socket" || return 1
  contains "$BEFORE" " key conflicts" || return 1
  [[ ! -S $DIR/run/cli-agent/daemon.sock ]] || { REASON="doctor started a daemon"; return 1 }
}

# Without the plugin loaded, doctor fails and exits 1.
# Outside a plugin shell (bash, scripts, cron) a missing plugin is only a
# warning: doctor must not fail there.
test_doctor_warns_without_plugin() {
  t_start || return 1
  cli doctor; local st=$?
  # `cli` runs the binary outside the plugin's shell, so no version is exported
  contains "$REPLY" "WARN  shell plugin" || return 1
  lacks "$REPLY" "FAIL" || return 1
}

# doctor --login asks the (fake) claude whether it is logged in; the email in
# its answer never reaches the report.
test_doctor_login_pass() {
  t_start || return 1
  cli doctor --login; local st=$?
  is $st 0 "exit status" || return 1
  contains "$REPLY" "PASS  login: claude" || return 1
  contains "$REPLY" "logged in (claude.ai)" || return 1
  lacks "$REPLY" "example.com" || return 1
  spawns; is "$REPLY" 0 "claude sessions started" || return 1
}

test_doctor_login_fail_names_the_login_command() {
  t_start FAKE_AUTH=loggedout || return 1
  cli doctor --login; local st=$?
  is $st 1 "exit status" || return 1
  contains "$REPLY" "FAIL  login: claude" || return 1
  contains "$REPLY" "-> claude auth login" || return 1
}

# doctor --full: one real turn through the daemon. The reply is the fake's
# echo of the prompt, which contains "pong". The user's conversation for this
# folder is not touched and no warm process is left behind.
test_doctor_full_passes_and_leaves_no_conversation() {
  t_start FAKE_STARTUP=0s || return 1
  cli doctor --full; local st=$?
  is $st 0 "exit status" || return 1
  contains "$REPLY" "uses a little quota" || return 1
  contains "$REPLY" "PASS  login: claude" || return 1
  contains "$REPLY" "PASS  real turn" || return 1
  spawns; is "$REPLY" 1 "claude sessions started" || return 1
  cli session; contains "$REPLY" "id: (none)" "doctor --full stored a conversation" || return 1
  cli daemon status
  lacks "$REPLY" "claude" "a warm session was left behind" || return 1
  [[ -z $(print -r -- $DIR/state/cli-agent/sessions/*(N)) ]] || { REASON="sessions dir not empty"; return 1 }
}

# With the daemon turned off, questions still work the cold way.
test_cold_path_without_daemon() {
  t_start CLI_AGENT_NO_DAEMON=1 CLI_AGENT_NO_WARM=1 FAKE_STARTUP=0s || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  ask hello "ECHO 1: hello" || return 1
  [[ ! -e $DIR/run/cli-agent/daemon.sock ]] || { REASON="a daemon was started"; return 1 }
}


# ---- main session (session.scope) ---------------------------------------------

typeset -g HOME_NOTE='Your tools run in $HOME, so use absolute paths.'

# stored_ids: the conversation ids stored (lock and pending files left out).
stored_ids() {
  local -a f=($DIR/state/cli-agent/sessions/*~*.(lock|pending|json)(N.))
  REPLY=$#f
}

# folder_scope: session.scope = "folder" for this test.
folder_scope() {
  mkdir -p $DIR/config/cli-agent
  print -r -- $'[session]\nscope = "folder"' > $DIR/config/cli-agent/config.toml
}

# Main scope (the default): two folders, one conversation and one claude
# process (running in $HOME); each message says where the shell is.
test_main_scope_two_folders_one_conversation() {
  t_start || return 1
  mkdir -p $DIR/a $DIR/b/.git && print 'ref: refs/heads/dev' > $DIR/b/.git/HEAD
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  t_line "!cd $DIR/a"; t_expect "PROMPT> " || return 1
  ask one "ECHO 1: one LOC<$DIR/a. $HOME_NOTE>" || return 1
  t_line "!cd $DIR/b"; t_expect "PROMPT> " || return 1
  ask two "ECHO 2: two LOC<$DIR/b (git repo $DIR/b, branch dev). $HOME_NOTE>" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
  stored_ids; is "$REPLY" 1 "stored conversation ids" || return 1
  grep -q "\"cwd\":\"$DIR\"" $DIR/spawn.log || { REASON="claude did not start in \$HOME: $(<$DIR/spawn.log)"; return 1 }
  cli session
  contains "$REPLY" "scope: main" || return 1
  contains "$REPLY" "key: main-claude" || return 1
}

# Folder scope: one conversation, and one process, per folder (M1).
test_folder_scope_one_process_per_folder() {
  t_start || return 1
  folder_scope
  mkdir -p $DIR/a $DIR/b
  t_line "cd $DIR/a"; t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask one "ECHO 1: one LOC<$DIR/a.>" || return 1
  t_line "!cd $DIR/b"; t_expect "PROMPT> " || return 1
  ask two "ECHO 1: two LOC<$DIR/b.>" 6 || return 1
  spawns; is "$REPLY" 2 "claude processes started" || return 1
  stored_ids; is "$REPLY" 2 "stored conversation ids" || return 1
}

# A tool call of the turn that runs `cli-agent ask` fails at once instead of
# waiting forever for the conversation lock its own turn holds.
test_nested_ask_fails_fast() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask "nested please" "NESTED exit=2 cli-agent: can't ask from inside a cli-agent turn" 4 || return 1
  ask again "ECHO 2: again" || return 1
}

# /new in one shell starts a new main conversation for every shell: the
# other shell, in another folder, then talks to the new one.
test_slash_new_in_main_scope_affects_other_shell() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask hello "ECHO 1: hello" || return 1
  ask again "ECHO 2: again" || return 1
  mkdir -p $DIR/elsewhere
  second_shell || return 1
  on Z2 t_line "cd $DIR/elsewhere"; on Z2 t_expect "PROMPT> " || return 1
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "$MARK" || return 1
  on Z2 t_line /new; on Z2 t_expect "new conversation (main session, every shell)" || return 1
  warm_ready 2 || return 1
  ask fresh "ECHO 1: fresh" || return 1
  spawns; is "$REPLY" 2 "claude processes started" || return 1
}

# Main session, one claude process, two tabs with different environments:
# each tab's commands see its own value (the Bash hook sources the sending
# tab's recorded environment), and a change in a tab is seen on its next
# question, without a restart. The recorded files are private.
test_main_scope_each_tab_its_own_env() {
  t_start || return 1
  # ONLYA is in the claude process's own environment (this tab starts it) but
  # not in the second tab's: its commands must not see it.
  t_line "export X=one ONLYA=a"; t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask "envprobe X" "ENVPROBE X=one" || return 1
  ask "envprobe ONLYA" "ENVPROBE ONLYA=a" || return 1
  second_shell || return 1
  on Z2 t_line "export X=two"; on Z2 t_expect "PROMPT> " || return 1
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "$MARK" || return 1
  on Z2 ask "envprobe X" "ENVPROBE X=two" || return 1
  on Z2 ask "envprobe ONLYA" "ENVPROBE ONLYA=unset" || return 1
  ask "envprobe X" "ENVPROBE X=one" || return 1
  ask "envprobe ONLYA" "ENVPROBE ONLYA=a" || return 1
  t_line '!export X="three 3"'; t_expect "PROMPT> " || return 1
  ask "envprobe X" "ENVPROBE X=three 3" || return 1
  on Z2 ask "envprobe X" "ENVPROBE X=two" || return 1
  spawns; is "$REPLY" 1 "claude processes started" || return 1
  grep -q -- '--settings' $DIR/spawn.log || { REASON="no --settings: $(<$DIR/spawn.log)"; return 1 }
  # private: folder 0700, files 0600
  zmodload -F zsh/stat b:zstat
  local f envd=$DIR/state/cli-agent/env
  local -a m
  zstat -o -A m +mode $envd; [[ $m[1] == *700 ]] || { REASON="env folder mode $m[1]"; return 1 }
  for f in $envd/*(N.); do
    zstat -o -A m +mode $f; [[ $m[1] == *600 ]] || { REASON="$f mode $m[1]"; return 1 }
  done
  # values never reach status
  cli daemon status
  [[ $REPLY != *three* && $REPLY != *two* ]] || { REASON="status shows env values: $REPLY"; return 1 }
}

# Folder scope keeps M1's behaviour: no hook, and a changed environment
# replaces the idle process (its commands then see the new value).
test_folder_scope_env_change_restarts() {
  t_start || return 1
  folder_scope
  t_line "export X=one"; t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  ask "envprobe X" "ENVPROBE X=one" || return 1
  t_line '!export X=two'; t_expect "PROMPT> " || return 1
  ask "envprobe X" "ENVPROBE X=two" 6 || return 1
  spawns; is "$REPLY" 2 "claude processes started" || return 1
  ! grep -q -- '--settings' $DIR/spawn.log || { REASON="folder scope got --settings"; return 1 }
}

# ---- upgrades -----------------------------------------------------------------

# A new build installed over the binary while a reply streams: the old
# daemon drains in place. The reply completes; the next question, from a
# second shell, waits for it and is answered by a new daemon.
test_upgrade_drains_old_daemon_in_place() {
  local base=$TMP/t$(( NSTART + 1 ))
  local bin=$base/bin release=$base/release
  mkdir -p $bin && cp $TMP/bin/cli-agent $bin/cli-agent || { REASON="copy failed"; return 1 }
  ( cd $ROOT && go build -ldflags "-X main.version=e2e-next" -o $bin/cli-agent.next ./cmd/cli-agent ) ||
    { REASON="build failed"; return 1 }
  t_start CLI_AGENT_BIN=$bin/cli-agent PATH=$bin:$TMP/bin:/usr/local/bin:/usr/bin:/bin FAKE_RELEASE=$release || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
  cli daemon status
  local old=${${REPLY#*\(pid }%%\)*}
  [[ $old == <-> ]] || { REASON="cannot read the daemon pid from: $REPLY"; return 1 }
  contains "$REPLY" "build dev, $bin/cli-agent" "old daemon's build" || return 1
  # a reply that streams until $release exists
  t_line "hold please"
  t_expect "HOLD started" || return 1
  mv -f $bin/cli-agent.next $bin/cli-agent || { REASON="install failed"; return 1 }
  second_shell || return 1
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "$MARK" || return 1   # its warm asks for the upgrade
  wait_until 5 "the old daemon to drain" eval 'cli daemon status; [[ $REPLY == *upgrading* ]]' || return 1
  on Z2 t_line "second"
  on Z2 t_expect "waiting for another tab" 6 || return 1
  wait_until 5 "the second turn to wait" turn_waiting || return 1
  pid_alive $old || { REASON="the old daemon exited during the reply"; return 1 }
  ! grep -qsF '\nsecond"' $DIR/stdin.log || { REASON="the second question reached claude during the reply"; return 1 }
  : > $release
  # the first reply was not cut short
  t_expect "HOLD done" 5 || return 1
  t_expect "PROMPT> " || return 1
  lacks "$BEFORE" "✗" "first reply" || return 1
  on Z2 t_expect "ECHO 1: second" 20 || return 1
  on Z2 t_expect "PROMPT> " || return 1
  _t_clean $PTY_OUT[Z2]$RAW
  lacks "$REPLY" "unavailable" "a cold fallback" || return 1
  cli daemon status
  local now=${${REPLY#*\(pid }%%\)*}
  [[ $now == <-> && $now != $old ]] || { REASON="daemon pid $old -> $now"; return 1 }
  contains "$REPLY" "build e2e-next, $bin/cli-agent" "new daemon's build" || return 1
  pid_alive $old && { REASON="the old daemon $old is still running"; return 1 }
  spawns; is "$REPLY" 2 "claude processes started" || return 1
  return 0
}


# ---- background turns (spec 2026-12-07, ADR 0006) -------------------------------

# bg_start [env...]: a shell in agent mode whose fake claude releases held
# turns once the file $REL exists.
typeset -g REL=""
bg_start() {
  REL=$TMP/t$(( NSTART + 1 ))/release
  t_start FAKE_RELEASE=$REL "$@" || return 1
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  warm_ready || return 1
}

# turn_files: the files named $1 in this test's turn folders.
turn_files() { REPLY=($DIR/run/cli-agent/turns/*/$1(N)) }

# Ctrl+Space while a reply streams: a shell prompt comes back and runs
# commands; when the turn ends the status line says so, and Ctrl+Space shows
# the whole reply and lands in agent mode. The turn folder is then gone.
test_background_ready_replay() {
  bg_start || return 1
  t_line "hold please"; t_expect "HOLD started" || return 1
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  t_line "echo SHELL""OK"; t_expect "SHELLOK" || return 1
  t_expect "PROMPT> " || return 1
  : > $REL
  t_expect "reply ready" 8 || return 1
  t_send $K_TOGGLE
  # the replay starts at the first byte not yet seen: "HOLD started" was
  # on screen already
  t_expect "HOLD done" || return 1
  lacks "$BEFORE" "HOLD started" "replay of seen output" || return 1
  t_expect "$MARK" || return 1
  [[ -z $(print -r -- $DIR/run/cli-agent/turns/*(N/)) ]] || { REASON="turn folder left: $(print -r -- $DIR/run/cli-agent/turns/*)"; return 1 }
  ask after "ECHO 2: after" || return 1
}

# The status line shows the tool the turn is running.
test_status_line_shows_tool_step() {
  bg_start || return 1
  t_line "tool please"; t_expect "TOOL start" || return 1
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  t_expect "Bash: echo toolstep" 6 || return 1
  : > $REL
  t_expect "reply ready" 8 || return 1
}

# A second tab's turn waits behind the first tab's; backgrounded, its status
# line says so, and it runs and ends once the first is released.
test_cross_tab_waiting() {
  bg_start || return 1
  t_line "hold please"; t_expect "HOLD started" || return 1
  second_shell || return 1
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "$MARK" || return 1
  on Z2 t_line "second"
  t_nap 30
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "PROMPT> " || return 1
  on Z2 t_expect "waiting for another tab" 6 || return 1
  ! grep -qsF '\nsecond"' $DIR/stdin.log || { REASON="the second question reached claude while the first held"; return 1 }
  : > $REL
  on Z2 t_expect "reply ready" 15 || return 1
  grep -qsF '\nsecond"' $DIR/stdin.log || { REASON="the second question never reached claude"; return 1 }
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "ECHO 2: second" 5 || return 1
}

# Killing the tab's shell stops its background turn: claude is interrupted and
# the stored output is deleted.
test_closing_the_tab_stops_the_turn() {
  bg_start || return 1
  t_line '!print $$ > '$DIR/shellpid; t_expect "PROMPT> " || return 1
  wait_until 3 "the shell pid file" test -s $DIR/shellpid || return 1
  local spid=$(<$DIR/shellpid)
  [[ $spid == <-> ]] || { REASON="no shell pid: $spid"; return 1 }
  t_line "hold please"; t_expect "HOLD started" || return 1
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  turn_files out; (( $#REPLY == 1 )) || { REASON="no out file"; return 1 }
  local outf=$REPLY[1]
  kill -KILL $spid
  zpty -d Z
  wait_until 8 "claude to be interrupted" grep -qs '"interrupt"' $DIR/stdin.log || return 1
  wait_until 8 "the out file to go" eval '[[ ! -e $outf ]]' || return 1
}

# A shell killed with SIGKILL leaves its turn folder (status.json): the next
# turn in another tab removes it (ADR 0006).
test_stale_turn_folder_pruned_by_next_turn() {
  bg_start || return 1
  t_line '!print $$ > '$DIR/shellpid; t_expect "PROMPT> " || return 1
  wait_until 3 "the shell pid file" test -s $DIR/shellpid || return 1
  local spid=$(<$DIR/shellpid)
  t_line "hold please"; t_expect "HOLD started" || return 1
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  local -a dead=($DIR/run/cli-agent/turns/*(N/))
  (( $#dead == 1 )) || { REASON="want one turn folder, have: $dead"; return 1 }
  kill -KILL $spid
  zpty -d Z
  wait_until 8 "claude to be interrupted" grep -qs '"interrupt"' $DIR/stdin.log || return 1
  [[ -d $dead[1] ]] || { REASON="the folder went before any prune"; return 1 }
  # another tab asks a question: its turn prunes the dead shell's folder
  second_shell || return 1
  on Z2 t_send $K_TOGGLE; on Z2 t_expect "$MARK" || return 1
  on Z2 t_line "hello"
  on Z2 t_expect "ECHO 1: hello" 15 || return 1
  wait_until 5 "the dead shell's folder to be pruned" eval '[[ ! -e $dead[1] ]]' || return 1
}

# Notification: OSC 9 only when the turn ends in the background.
test_notification_only_when_detached() {
  bg_start TERM_PROGRAM=ghostty || return 1
  t_line "hold one"; t_expect "HOLD started" || return 1
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  : > $REL
  t_expect "reply ready" 8 || return 1
  [[ $RAW == *$'\e]9;cli-agent: reply ready\a'* ]] || { REASON="no OSC 9 in the output"; return 1 }
  t_send $K_TOGGLE; t_expect "$MARK" || return 1
  # watched: no notification
  RAW=""
  rm -f $REL
  t_line "hold two"; t_expect "HOLD started" || return 1
  : > $REL
  t_expect "HOLD done" 5 || return 1
  t_expect "$MARK" || return 1
  [[ $RAW != *$'\e]9;'* ]] || { REASON="notified for a watched turn"; return 1 }
}

t_run_tests e2e "${1-}"
