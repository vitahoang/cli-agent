# Shared pty driver for the zsh test suites (shell/test/run.zsh,
# test/e2e/run.zsh). Source it after `emulate -R zsh`. The suite defines
# t_start, which must start the shell under test as `zpty Z ...`.
setopt extended_glob pipe_fail
zmodload zsh/zpty zsh/zselect zsh/datetime zsh/stat

# Keys.
typeset -g K_TOGGLE=$'\0' K_ENTER=$'\r' K_STAB=$'\e[Z' K_ALTA=$'\ea' \
  K_UP=$'\e[A' K_DOWN=$'\e[B' K_CTRLC=$'\x03' K_CTRLJ=$'\n' K_ESC=$'\e' \
  K_SHOW=$'\x18s'   # Ctrl+X s: test widget printing PREDISPLAY/BUFFER/...

typeset -g OUT="" RAW="" BEFORE="" REASON=""
# PTY is the zpty name the helpers drive (a test with two shells switches it)
typeset -g PTY=Z
integer -g TIMEOUT=${T_TIMEOUT:-5}   # T_TIMEOUT: slower CI runners

t_send() { zpty -w -n $PTY "$1" }
# t_nap <hundredths>: wait that long, reading the shell's output meanwhile.
# Waits must read: on macOS the shell's tcsetattr(TCSADRAIN), which zsh calls
# between commands, blocks until the terminal side has read all output, so a
# harness that only sleeps or polls files freezes the shell.
t_nap() {
  local deadline=$(( EPOCHREALTIME + $1 / 100.0 )) c
  while :; do
    while zpty -rt $PTY c 2>/dev/null; do RAW+=$c; OUT+=$c; done
    (( EPOCHREALTIME < deadline )) || return 0
    zselect -t 1
  done
}
t_line() { zpty -w -n $PTY "$1$K_ENTER" }

_t_clean() {
  local s=$1
  s=${s//$'\e'\][^$'\a']#$'\a'/}                 # OSC ... BEL
  s=${s//$'\e'\[[0-9;?]#[ -\/]#[@-~]/}           # CSI
  s=${s//$'\e'[=>]/}
  s=${s//$'\r'/}
  while [[ $s == *[^$'\b\n']$'\b'* ]]; do s=${s//[^$'\b\n']$'\b'/}; done   # apply backspaces
  REPLY=$s
}

# t_expect <literal> [timeout]: wait until <literal> appears in the cleaned
# output; consume everything up to and including it. BEFORE holds what was
# consumed before the match.
t_expect() {
  local lit=$1 chunk
  local deadline=$(( EPOCHREALTIME + ${2:-$TIMEOUT} ))
  while :; do
    while zpty -rt $PTY chunk 2>/dev/null; do RAW+=$chunk; OUT+=$chunk; done
    _t_clean $OUT
    if [[ $REPLY == *"$lit"* ]]; then
      BEFORE=${REPLY%%"$lit"*}
      OUT=${REPLY#*"$lit"}
      return 0
    fi
    if (( EPOCHREALTIME > deadline )); then
      REASON="timeout waiting for ${(qqqq)lit}; output tail: ${(qqqq)${REPLY[-300,-1]}}"
      return 1
    fi
    zselect -t 1
  done
}

# Round trip to the shell: run a command and wait for its unique output, so
# everything sent before it has been processed. BEFORE then holds the output
# since the previous match.
integer -g NSYNC=0
t_sync() {
  (( NSYNC++ ))
  t_line "print SYNC\$(( $NSYNC * 1000 ))"
  t_expect "SYNC$(( NSYNC * 1000 ))"
}

is() { [[ $1 == $2 ]] || { REASON="expected ${(qqqq)2}, got ${(qqqq)1}${3:+ ($3)}"; return 1 } }
contains() { [[ $1 == *"$2"* ]] || { REASON="expected ${(qqqq)1} to contain ${(qqqq)2}${3:+ ($3)}"; return 1 } }
lacks() { [[ $1 != *"$2"* ]] || { REASON="expected ${(qqqq)1} not to contain ${(qqqq)2}${3:+ ($3)}"; return 1 } }

# t_run_tests <label> [pattern]: run every test_* function (matching
# *pattern*), print ok/FAIL lines and a summary; status 1 on any failure.
# t_teardown, when defined, runs after each test. t_skip <name>, when defined,
# returns true for a test the suite leaves out of this run (the bash suite's
# ble.sh mode uses it).
t_run_tests() {
  local label=$1 pat=${2-} t
  integer pass=0 fail=0
  for t in ${(ok)functions[(I)test_*]}; do
    [[ -n $pat && $t != *$pat* ]] && continue
    (( ${+functions[t_skip]} )) && t_skip $t && continue
    REASON=""
    if $t; then (( pass++ )); print -r -- "ok   ${t#test_}"
    else (( fail++ )); print -r -- "FAIL ${t#test_}: $REASON"; fi
    zpty -d Z 2>/dev/null
    (( ${+functions[t_teardown]} )) && t_teardown
  done
  print -r -- "$label: $pass passed, $fail failed"
  (( fail == 0 ))
}
