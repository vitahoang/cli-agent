#!/usr/bin/env zsh
# zpty-driven tests for shell/cli-agent.bash.
#
#   zsh shell/test/run-bash.zsh            run every test
#   zsh shell/test/run-bash.zsh PATTERN    run tests whose name matches *PATTERN*
#
# Each test starts a fresh interactive bash in a pseudo-terminal with a
# throw-away HOME, a fake `cli-agent` (shell/test/fake-cli-agent) that logs its
# calls, and the plugin sourced from the repo root. Keys are written to the pty
# and the output is read back with timeouts.
#
# T_BASH picks the bash under test (default: bash on PATH). T_BASH_OLD is a
# bash older than 4.4 for the version-refusal test; without one the test is
# skipped with a note (BASH_VERSINFO is readonly, so it cannot be faked).
emulate -R zsh
typeset -g ROOT=${0:A:h:h:h}
source $ROOT/shell/test/pty.zsh
typeset -g PLUGIN=$ROOT/cli-agent.plugin.bash
typeset -g PLUGIN_ZSH=$ROOT/shell/cli-agent.zsh
typeset -g BASH=${T_BASH:-bash}
# A bash < 4.4: $T_BASH_OLD, else the first old bash found, else none.
typeset -g BASH_OLD=${T_BASH_OLD:-}
if [[ -z $BASH_OLD ]]; then
  typeset -g c
  for c in bash4.3 bash-4.3 /usr/local/bin/bash4.3 /opt/homebrew/bin/bash4.3 \
           /tmp/claude-1002/s/258259162019/scratchpad/bash43/bin/bash; do
    if [[ -x $c ]] && ! $c -c '(( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) ))'; then
      BASH_OLD=$c; break
    fi
  done
fi
typeset -g REAL_HOME=$HOME
# T_BLESH=1 runs the suite with ble.sh loaded before the integration (plan A9).
# ble.sh replaces readline with its own line editor, so the plugin takes its
# ble paths. It also needs a window size, which zpty does not give (COLUMNS=0).
typeset -g BLESH=${T_BLESH:-}
typeset -g BLESH_FILE=${T_BLESH_FILE:-$REAL_HOME/.local/share/blesh/ble.sh}
if [[ -n $BLESH && ! -r $BLESH_FILE ]]; then
  print -r -- "skip: ble.sh not found at $BLESH_FILE"
  exit 0
fi
typeset -g TMP=$(mktemp -d ${TMPDIR:-/tmp}/cli-agent-bash-test.XXXXXX)
trap 'zpty -d Z 2>/dev/null; rm -rf -- $TMP' EXIT
mkdir -p $TMP/fakebin
typeset -g DIR="" FAKE_LOG=""
integer -g NSTART=0
cp $ROOT/shell/test/fake-cli-agent $TMP/fakebin/cli-agent
chmod +x $TMP/fakebin/cli-agent


# ---- pty driver ---------------------------------------------------------------

# t_start [rc-lines-before-source] [rc-lines-after-source] [extra env assignments...]
t_start() {
  local before=${1-} after=${2-}; shift $(( $# < 2 ? $# : 2 ))
  zpty -d Z 2>/dev/null
  DIR=$TMP/t$(( ++NSTART )); mkdir -p $DIR/state
  FAKE_LOG=$DIR/fake.log
  OUT="" RAW=""
  NPING=0   # the test widget's counter starts over with the shell
  # In ble mode, ble.sh loads first, as it does in a user's rc file.
  local ble=""
  [[ -n $BLESH ]] && ble="stty rows 24 cols 80 2>/dev/null"$'\n'"source ${(q)BLESH_FILE}"
  cat > $DIR/.bashrc <<EOF
PS1='PROMPT> '
HISTFILE=$DIR/bhist HISTSIZE=100
$ble
$before
source ${(q)PLUGIN}
# A test widget: answers with PING<n>, then runs the command in $HOME/.testcmd
# (so the caller can wait for PING and then read the command's output). It
# needs no Enter, so it works while agent mode is on (Enter would send the line
# to the agent). Like t_show in the zsh suite.
_np=0
bind -x '"\C-x\C-p": _np=\$((_np+1)); echo PING\$((_np*1000)); eval "\$(cat \$HOME/.testcmd 2>/dev/null)"'
# A test widget: writes the line buffer to $HOME/.showbuf, so a test can read
# what a key left there (newlines kept). Needs no Enter either. Bound in every
# map, so it works from vi insert and command mode too.
for _m in emacs vi-insert vi-command; do
  bind -m \$_m -x '"\C-xs": printf "%s" "\$READLINE_LINE" > \$HOME/.showbuf; echo SHOWN'
  bind -m \$_m -x '"\C-xl": printf "%s" "\${#READLINE_LINE}" > \$HOME/.showlen; echo SHOWNLEN'
done
# A test widget: empties the line buffer (t_clear). Under ble.sh the buffer
# lives in _ble_edit_str, so it is replaced through ble-edit/content/replace,
# as the plugin does; readline's Ctrl+U only kills to the start of the current
# line, which leaves the earlier lines of a multi-line buffer behind.
_t_clear() {
  READLINE_LINE=""; READLINE_POINT=0
  [[ -n \${BLE_VERSION-} ]] && ble-edit/content/replace 0 "\${#_ble_edit_str}" ""
  echo CLEARED
}
for _m in emacs vi-insert vi-command; do
  bind -m \$_m -x '"\C-xu": _t_clear'
done
# A test widget: the PROMPT_COMMAND entries, joined by "; ", the first entry,
# and the number of entries holding our hook. A string stays as it is, so the
# same assertion works whether PROMPT_COMMAND is a string or an array (ble.sh
# keeps an array, with its own prompt hook in it).
_t_pc() {
  local -a e; local x n=0
  if [[ \${PROMPT_COMMAND@a} == *a* ]]; then e=("\${PROMPT_COMMAND[@]}"); else e=("\$PROMPT_COMMAND"); fi
  for x in "\${e[@]}"; do [[ \$x =~ (^|[^[:alnum:]_])_cli_agent_precmd([^[:alnum:]_]|\$) ]] && ((n++)); done
  local IFS='; '
  echo "PCF=\${e[0]-} PCN=\$n PC=\${e[*]}"
}
# A test widget: the ble.sh keymap entry for a map and a key, written to
# $HOME/.bleentry (read the way ble keeps it: the keycode from ble-decode-kbd,
# then _ble_decode_<map>_kmap_). Needs no Enter, so it works while on.
_t_ble() {
  local m=\$1 key=\$2 kc e
  ble-decode-kbd "keyseq:\$key" 2>/dev/null; kc=\$ret
  local -n km=_ble_decode_\${m}_kmap_
  e=\${km[\$kc]-}
  printf '%s' "\$e" > \$HOME/.bleentry
  echo BLEOK
}
$after
EOF
  local -x HOME=$DIR XDG_STATE_HOME=$DIR/state TERM=xterm-256color \
    FAKE_LOG=$FAKE_LOG CLI_AGENT_BIN=$TMP/fakebin/cli-agent \
    PATH=$TMP/fakebin:/usr/local/bin:/usr/bin:/bin LC_ALL=C.UTF-8
  local -x FAKE_BACKENDS CLI_AGENT_KEY_TOGGLE CLI_AGENT_KEY_MODE CLI_AGENT_KEY_BACKEND CLI_AGENT_COLOR
  unset FAKE_BACKENDS CLI_AGENT_KEY_TOGGLE CLI_AGENT_KEY_MODE CLI_AGENT_KEY_BACKEND CLI_AGENT_COLOR
  local a; for a in "$@"; do local -x "$a"; done
  zpty Z $BASH --rcfile $DIR/.bashrc -i
  t_expect 'PROMPT> ' || { REASON="shell did not start: $REASON"; return 1 }
}

# Round trip to the shell (bash's echo, not zsh's print).
integer -g NSYNC=0
t_sync() {
  (( NSYNC++ ))
  t_line "echo SYNC\$(( $NSYNC * 1000 ))"
  t_expect "SYNC$(( NSYNC * 1000 ))"
}

# t_ping [cmd]: run <cmd> in the shell through the test widget (no Enter, so it
# works while agent mode is on), then wait for the round trip.
integer -g NPING=0
t_ping() {
  (( NPING++ ))
  [[ -n ${1-} ]] && print -r -- "$1" > $DIR/.testcmd
  t_send $'\x18\x10'
  t_expect "PING$(( NPING * 1000 ))"
}

# t_show: ask the test widget for the line buffer (newlines kept), in SHOW_BUF.
typeset -g SHOW_BUF
t_show() {
  t_send $'\x18s'
  t_expect SHOWN || return 1
  SHOW_BUF=$(<$DIR/.showbuf)
}

# t_clear: empty the line buffer. Readline's Ctrl+U only kills to the start of
# the current line, so under ble.sh (which keeps a multi-line buffer) it leaves
# the earlier lines behind; there the test widget's clear key does the job.
t_clear() {
  if [[ -n $BLESH ]]; then
    t_send $'\x18u'
    t_expect CLEARED || return 1
  else
    t_send $'\x15'
  fi
}

# t_showlen: the length of the line buffer, in SHOW_LEN. A trailing newline
# survives this, where a command substitution would strip it.
typeset -g SHOW_LEN
t_showlen() {
  t_send $'\x18l'
  t_expect SHOWNLEN || return 1
  SHOW_LEN=$(<$DIR/.showlen)
}

# t_skip <name>: in ble mode only the ble-relevant tests run (plan A9). The
# readline-rendering tests assert readline's own in-place redraw and SGR
# spelling, which ble.sh replaces with its own line editor; the behaviour they
# cover (rows 2 and 7) is checked by the ble-specific tests instead.
t_skip() {
  [[ -n $BLESH ]] || return 1
  case $1 in
    test_marker_in_place|test_marker_in_place_coloured_prompt) return 0 ;;
    # readline's own maps and listings: ble.sh replaces readline with its own
    # line editor, so these describe a mechanism ble does not use. Row 1 (a key
    # the plugin takes is put back exactly) is checked in ble's own keymaps by
    # test_ble_off_restores_user_binding, and row 18 (vi modes) is not one of
    # the rows that must hold under ble.sh (plan A9).
    test_off_restores_every_map|test_off_restores_key_given_in_another_spelling|\
    test_off_restores_x_command_with_control_char|test_toggle_vi_maps|\
    test_agent_keys_vi_maps) return 0 ;;
    # The toggle at a continuation prompt: ble.sh draws its own continuation
    # prompt and has no PS2 handling (the toggle keeps its old behaviour there),
    # so these describe the readline path only.
    test_toggle_at_ps2_does_nothing|test_toggle_at_ps2_then_primary|\
    test_toggle_at_ps2_enter_still_sends|test_toggle_user_ps2_kept|\
    test_toggle_default_ps2_kept|test_toggle_after_ctrl_c_at_ps2) return 0 ;;
  esac
  return 1
}

# ---- fake log -------------------------------------------------------------------

# Calls as lines with the unit separator shown as " | ".
log_calls() {
  reply=()
  [[ -f $FAKE_LOG ]] || return 0
  reply=("${(@f)$(<$FAKE_LOG)}")
  reply=("${(@)reply//$'\x1f'/ | }")
}
log_has() { log_calls; (( ${reply[(Ie)$1]} )) || { REASON="fake log lacks ${(qqqq)1}; log: ${(j:; :)${(qqqq)reply}}"; return 1 } }
log_count() { log_calls; REPLY=${#${(M)reply:#$~1}} }
log_none() { # log_none <pattern>
  log_calls
  local -a m=(${(M)reply:#$~1})
  (( $#m == 0 )) || { REASON="unexpected fake call(s) ${(j:; :)${(qqqq)m}}"; return 1 }
}

# wait_log <exact entry>: the fake's log gains it within 2 s (async calls).
wait_log() {
  local deadline=$(( EPOCHREALTIME + 2 ))
  while (( EPOCHREALTIME < deadline )); do
    log_calls; (( ${reply[(Ie)$1]} )) && return 0
    t_nap 5
  done
  REASON="fake log lacks ${(qqqq)1} after 2 s; log: ${(j:; :)${(qqqq)reply}}"
  return 1
}

# =================================================================================
# Tests
# =================================================================================

# The plugin exports its protocol number for `cli-agent doctor`; children of
# the shell (the binary) see it.
test_plugin_exports_protocol_version() {
  t_start || return 1
  t_line 'echo PV=$(printenv CLI_AGENT_PLUGIN_VERSION)'
  t_expect "PV=1" || return 1
}

# bash-it and oh-my-bash link the entry file into their own folder. bash cannot
# read a link's target without starting a process, and the load rule is "never
# spawn a process while the integration loads", so the entry file does not
# resolve the link: with no shell/cli-agent.bash next to it, it prints one line
# and defines nothing.
test_plugin_symlink_without_root_refuses() {
  local d=$TMP/link1; mkdir -p $d
  ln -s $PLUGIN $d/cli-agent.plugin.bash
  local out
  out=$(env -i HOME=$d PATH=/usr/bin:/bin $BASH --norc -i -c \
    "source $d/cli-agent.plugin.bash; echo AFTER; echo PV=\${CLI_AGENT_PLUGIN_VERSION-unset}; echo FN=\$(type -t _cli_agent_precmd)" 2>&1)
  contains "$out" "cli-agent: cannot find shell/cli-agent.bash next to $d/cli-agent.plugin.bash; source the real file, not a link" || return 1
  contains "$out" 'AFTER' || return 1
  contains "$out" 'PV=unset' || return 1
  lacks "$out" '_cli_agent_precmd' || return 1
}

# The same link, with CLI_AGENT_ROOT pointing at the repo: the entry file falls
# back to $CLI_AGENT_ROOT/shell/cli-agent.bash and the plugin loads.
test_plugin_symlink_with_root_loads() {
  local d=$TMP/link2; mkdir -p $d
  ln -s $PLUGIN $d/cli-agent.plugin.bash
  local out
  out=$(env -i HOME=$d PATH=/usr/bin:/bin CLI_AGENT_ROOT=$ROOT $BASH --norc -i -c \
    "source $d/cli-agent.plugin.bash; echo AFTER; echo PV=\${CLI_AGENT_PLUGIN_VERSION-unset}" 2>&1)
  contains "$out" 'AFTER' || return 1
  contains "$out" 'PV=1' || return 1
  lacks "$out" 'cannot find' || return 1
}

# Sourcing the real path still loads the plugin, with no CLI_AGENT_ROOT.
test_plugin_real_path_loads() {
  local out
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin $BASH --norc -i -c \
    "source ${(q)PLUGIN}; echo AFTER; echo PV=\${CLI_AGENT_PLUGIN_VERSION-unset}" 2>&1)
  contains "$out" 'AFTER' || return 1
  contains "$out" 'PV=1' || return 1
}

# It also exports which shell it is and its pid, so doctor can tell a shell
# that loaded it from one that merely inherited the variables.
test_plugin_exports_shell_and_pid() {
  t_start || return 1
  t_line 'echo SH=$(printenv CLI_AGENT_SHELL) $( [[ $(printenv CLI_AGENT_SHELL_PID) == $$ ]] && echo PIDOK )'
  t_expect "SH=bash PIDOK" || return 1
}

# The effective keys, in readline notation, exactly the bash defaults in
# internal/keymap/chord.go (DefaultKeysFor("bash")): anything else makes the
# daemon's key-scan cache look stale.
test_exports_effective_keys() {
  t_start || return 1
  t_line 'echo KEYS=$(printenv CLI_AGENT_KEYS)E'
  t_expect 'KEYS=toggle=\C-@ mode=\e[Z backend=\ea newline=\e\C-mE' || return 1
}

test_exports_overridden_keys() {
  t_start "CLI_AGENT_KEY_TOGGLE='\\C-g' CLI_AGENT_KEY_MODE='\\em' CLI_AGENT_KEY_BACKEND='\\eb'" || return 1
  t_line 'echo KEYS=$(printenv CLI_AGENT_KEYS)E'
  t_expect 'KEYS=toggle=\C-g mode=\em backend=\eb newline=\e\C-mE' || return 1
}

# Re-sourcing keeps the state (agent mode included) and never doubles the
# prompt hook.
test_resource_keeps_state_and_hooks() {
  t_start || return 1
  t_line '_cli_agent_on=1; echo ON=$_cli_agent_on'
  t_expect 'ON=1' || return 1
  # agent mode is on, so a shell command must go through the test widget
  t_ping "source ${(q)PLUGIN}; echo ON=\$_cli_agent_on; _t_pc" || return 1
  t_expect 'ON=1' || return 1
  t_expect 'PCN=1' || return 1
  t_ping '_t_pc' || return 1
  t_expect 'PCN=1' || return 1
  # A user's own PROMPT_COMMAND entry is kept, after ours, once.
  zpty -d Z 2>/dev/null
  t_start 'PROMPT_COMMAND="echo user-pc"' || return 1
  t_line '_t_pc'
  t_expect 'PCN=1' || return 1
  t_expect 'echo user-pc' || return 1
  t_ping "source ${(q)PLUGIN}; _t_pc" || return 1
  t_expect 'PCN=1' || return 1
  t_expect 'echo user-pc' || return 1
}

# Re-sourcing while agent mode is on keeps the agent-mode keys: Ctrl+J still
# inserts a newline, it does not go back to sending the line.
test_resource_while_on_keeps_keys() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_ping "source ${(q)PLUGIN}; echo ON=\$_cli_agent_on" || return 1
  t_expect 'ON=1' || return 1
  t_send one
  t_send $K_CTRLJ
  t_send two
  t_show || return 1
  is "$SHOW_BUF" $'one\ntwo' "line buffer after a re-source" || return 1
  log_none 'ask*' || return 1
}

# The agent-mode keys work in the vi maps too: Shift+Tab, Alt+A, Up/Down,
# Ctrl+J and Alt+Enter, from insert mode and from command mode.
test_agent_keys_vi_maps() {
  t_start 'set -o vi' "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\n' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  # insert mode: Shift+Tab cycles the mode, Alt+A the backend
  t_send $K_STAB
  t_expect '✦ claude [acceptEdits] ❯' || return 1
  t_send $K_ALTA
  t_expect '✦ codex [suggest] ❯' || return 1
  # insert mode: Ctrl+J and Alt+Enter insert a newline
  t_send one
  t_send $K_CTRLJ
  t_send two
  t_show || return 1
  is "$SHOW_BUF" $'one\ntwo' "Ctrl+J in vi insert" || return 1
  t_clear || return 1
  t_send one
  t_send $'\e\r'
  t_send two
  t_show || return 1
  is "$SHOW_BUF" $'one\ntwo' "Alt+Enter in vi insert" || return 1
  t_clear || return 1
  # command mode: Ctrl+J inserts a newline (x would delete it, so check the
  # length)
  t_send $'\e'
  t_send $K_CTRLJ
  t_showlen || return 1
  is "$SHOW_LEN" 1 "Ctrl+J in vi command" || return 1
  # back to insert mode: clear the line, send a message, so the history has one
  t_send 'i'
  t_clear || return 1
  t_send 'vimsg'
  t_send $K_ENTER
  t_expect 'REPLY:vimsg' || return 1
  t_expect '✦ codex [suggest] ❯' || return 1
  # command mode: Up/Down walk the agent history; Down from the newest entry
  # gives back the draft line, which is what was in the buffer
  t_send $'\e'
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" vimsg "Up in vi command" || return 1
  t_send $K_DOWN; t_show || return 1
  is "$SHOW_BUF" vimsg "Down in vi command gives the draft back" || return 1
  # off: the keys are the shell's again, Ctrl+J accepts the line
  t_send 'i'
  t_clear || return 1
  t_send $K_TOGGLE
  t_send 'echo V$((0))I'
  t_send $K_CTRLJ
  t_expect 'V0I' || return 1
}

# In vi command mode k and j walk the agent history, as in zsh (spec row 18:
# the keys work in vi maps). Off, they are the shell's again: k and j are
# previous-history and next-history there.
test_vi_command_kj_walk_history() {
  t_start 'set -o vi' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send 'kmsg'
  t_send $K_ENTER
  t_expect 'REPLY:kmsg' || return 1
  t_expect "$MARK_MANUAL" || return 1
  # command mode: k goes up to the entry just sent, j comes back to the draft
  t_send 'draft'
  t_send $'\e'
  t_send 'k'; t_show || return 1
  is "$SHOW_BUF" kmsg "k in vi command walks up" || return 1
  t_send 'j'; t_show || return 1
  is "$SHOW_BUF" draft "j in vi command gives the draft back" || return 1
  # off: k is previous-history again, so it does not touch the agent history
  t_send 'i'
  t_clear || return 1
  t_send $K_TOGGLE
  t_send 'echo K$((0))J'
  t_send $K_ENTER
  t_expect 'K0J' || return 1
}

# Two on/off cycles put every map back exactly: the whole bind -p, -s and -X
# listings are the same before and after, in emacs, vi-insert and vi-command.
# This also covers keys that were unbound (Alt+Enter) and the second cycle.
# bash 4.4 cannot delete a shell-function table entry, so after off `bind -X`
# still lists the key with an empty command. That entry is inert (a later
# macro, readline function or -x binding all work), so empty entries are
# ignored; a leftover function name is still a failure.
test_off_restores_every_map() {
  t_start 'set -o vi' || return 1
  local m f
  for m in emacs vi-insert vi-command; do
    t_line "bind -p -m $m > \$HOME/p.$m.before; bind -s -m $m > \$HOME/s.$m.before; bind -X -m $m > \$HOME/x.$m.before"
    t_expect 'PROMPT> ' || return 1
  done
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE; t_sync || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE; t_sync || return 1
  for m in emacs vi-insert vi-command; do
    t_line "bind -p -m $m > \$HOME/p.$m.after; bind -s -m $m > \$HOME/s.$m.after; bind -X -m $m > \$HOME/x.$m.after"
    t_expect 'PROMPT> ' || return 1
  done
  # bash 4.4 cannot delete a shell-function table entry, so after off `bind -X`
  # still lists the key with an empty command. That entry is inert (a later
  # macro, readline function or -x binding all work), so empty entries are
  # ignored there; a leftover function name is still a failure. 5.x clears the
  # entry by itself, so on 5.x the filter is not applied and a real leak (a
  # missed bind -r leaving an empty -x command) would show up.
  local old=0
  $BASH -c '(( BASH_VERSINFO[0] < 5 ))' && old=1
  for m in emacs vi-insert vi-command; do
    for f in p s x; do
      local before=$DIR/$f.$m.before after=$DIR/$f.$m.after
      if [[ $f == x ]] && (( old )); then
        awk '!/": ""$/' $before > $before.kept
        awk '!/": ""$/' $after > $after.kept
        before=$before.kept after=$after.kept
      fi
      if ! diff -q $before $after >/dev/null; then
        REASON="$f.$m changed: $(diff $before $after | head -4 | tr '\n' ' ')"
        return 1
      fi
    done
  done
}

# The default path never normalises a listing: the byte form of a key is only
# needed when the user gave a CLI_AGENT_KEY_* override, and that path forks. A
# stub counts the calls, so a regression that normalises on every literal miss
# (the round-1 latency) fails here.
test_default_path_does_not_normalise() {
  t_start || return 1
  t_line '_cli_agent_key_bytes() { (( KBN++ )); REPLY=""; return 1; }; KBN=0'
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_sync || return 1
  t_line 'echo KBN=$KBN'
  t_expect 'KBN=0' || return 1
}

# A C/POSIX locale turns convert-meta on, and readline then prints an ESC prefix
# as \M-: the default Up is "\M-[A", not "\e[A". The save must still find it,
# or off runs bind -r on Up and the key is dead after one cycle.
test_off_restores_keys_in_c_locale() {
  t_start 'history -s "echo shellhist"' '' 'LC_ALL=C' 'LANG=' || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE; t_expect 'PROMPT> ' || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" "echo shellhist" "Up after a cycle in a C locale" || return 1
}

# A "jk" macro in vi-insert makes plain j a prefix there, so j is not listed
# as self-insert; the plugin must not save it as unbound in that map, or off
# runs bind -m vi-insert -r j and typing j then another key loses the j.
test_off_keeps_vi_insert_j_with_jk_macro() {
  t_start 'set -o vi; bind -m vi-insert "\"jk\": vi-movement-mode"' || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE; t_expect 'PROMPT> ' || return 1
  t_send 'jx'; t_show || return 1
  is "$SHOW_BUF" 'jx' "typing j then x in vi-insert after a cycle" || return 1
}

# The toggle is a macro: stash, accept-line, unstash. The unstash key is read
# after the prompt hook has run, so off must leave it bound until it fires.
# Otherwise it self-inserts as \C-x\C-b into the line the user gets back.
test_off_leaves_no_pending_unstash_key() {
  t_start 'set -o vi' || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE; t_expect 'PROMPT> ' || return 1
  t_show || return 1
  is "$SHOW_BUF" '' "no key left in the line after off" || return 1
}

# A key given in a spelling readline does not print (\C-T for \C-t, \M-a for
# \ea) is still saved and restored: the lookup uses readline's own spelling, so
# off puts the user's binding back instead of removing it.
test_off_restores_key_given_in_another_spelling() {
  t_start "CLI_AGENT_KEY_MODE='\\C-T'" || return 1
  # the user's own binding on the key we are about to take
  t_line "bind -m emacs '\"\\C-t\": beginning-of-line'"
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_sync || return 1
  t_line "bind -p -m emacs | grep -F '\"\\C-t\":'"
  t_expect '"\C-t": beginning-of-line' || return 1
}

# A user's -x binding whose command string holds a control character is put
# back with the character, not with readline's spelling of it: a literal tab
# prints as \C-i, and restoring the two letters C and i would change the
# command. The key is one the plugin takes, so the save/restore path runs.
# The tab is built with printf so no literal tab is typed at the pty (readline
# would take it as completion); the listing is compared before and after.
test_off_restores_x_command_with_control_char() {
  t_start "CLI_AGENT_KEY_MODE='\\C-T'" || return 1
  # the user's own -x binding on the key we are about to take, with a tab in it
  t_line 'tab=$(printf "\t"); bind -m emacs -x "\"\C-t\": echo a${tab}b"'
  t_expect 'PROMPT> ' || return 1
  t_line "bind -X -m emacs | grep -F '\"\\C-t\"' > \$HOME/x.before"
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_sync || return 1
  t_line "bind -X -m emacs | grep -F '\"\\C-t\"' > \$HOME/x.after"
  t_expect 'PROMPT> ' || return 1
  # the restored command is the same text, tab and all
  t_line 'cmp -s $HOME/x.before $HOME/x.after && echo XSAME || echo XDIFF'
  t_expect 'XSAME' || return 1
}

# The bind -X listing quotes the key field and escapes a quote inside it, so a
# key that is itself a quote prints as "\"". The index must read the whole
# field: a key the plugin takes can be written in another spelling, and the
# lookup compares bytes, so a key cut at the first quote would never match.
test_index_reads_escaped_quote_in_key() {
  local out
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin $BASH --norc -i -c 'source '"${(q)PLUGIN}"'; declare -A ix; x=("\"\\\"\": \"echo quoted\""); _cli_agent_index ix x; printf "%s\n" "${!ix[@]}"' 2>/dev/null)
  is "$out" '\"' "key with an escaped quote is read whole" || return 1
}

# PROMPT_COMMAND as an array (bash 5.1+) gets our function first, once.
test_resource_keeps_array_prompt_command() {
  t_start "PROMPT_COMMAND=('echo user-pc')" || return 1
  t_line '_t_pc'
  t_expect 'PCN=1' || return 1
  t_expect 'echo user-pc' || return 1
  t_line "source ${(q)PLUGIN}; _t_pc"
  t_expect 'PCN=1' || return 1
  t_expect 'echo user-pc' || return 1
}

# Our hook inside a user's own string is recognised, so it is not added twice;
# a user function whose name merely starts the same way is left alone.
test_resource_recognises_hook_in_user_string() {
  t_start 'PROMPT_COMMAND="echo hi; _cli_agent_precmd"' || return 1
  t_line '_t_pc'
  t_expect 'PCN=1' || return 1
  t_expect 'echo hi' || return 1
  zpty -d Z 2>/dev/null
  t_start 'PROMPT_COMMAND="echo _cli_agent_precmd_other"' || return 1
  t_line '_t_pc'
  t_expect 'PCN=1' || return 1
  t_expect 'echo _cli_agent_precmd_other' || return 1
}

# A user's string PROMPT_COMMAND that ends in a semicolon (or blanks after
# one) is joined without a doubled ";;", which bash rejects at every prompt.
test_resource_strips_trailing_semicolon() {
  local pc
  for pc in 'history -a;' 'history -a ; '; do
    zpty -d Z 2>/dev/null
    t_start "PROMPT_COMMAND='$pc'" || return 1
    t_line '_t_pc'
    t_expect 'PCN=1' || return 1
    t_expect 'history -a' || return 1
    lacks "$RAW" 'syntax error' "prompt with PROMPT_COMMAND=$pc" || return 1
    # the toggle still works: on, then off again
    t_send $K_TOGGLE
    t_expect "$MARK_MANUAL" || return 1
    t_send $K_TOGGLE
    t_sync || return 1
    lacks "$BEFORE" "$MARK_MANUAL" "marker after toggle off" || return 1
  done
}

# bash < 4.4: one line on stderr, nothing defined, and the rc file keeps going.
test_version_refusal() {
  if [[ ! -x $BASH_OLD ]]; then
    print -- "     (no bash older than 4.4 at $BASH_OLD, skipped)"
    return 0
  fi
  local out
  out=$($BASH_OLD --norc -i -c "source ${(q)PLUGIN}; echo AFTER; echo PV=\${CLI_AGENT_PLUGIN_VERSION-unset}" 2>&1)
  contains "$out" 'cli-agent: needs bash >= 4.4' || return 1
  contains "$out" 'AFTER' || return 1
  contains "$out" 'PV=unset' || return 1
  # The same refusal in a pty, where the rc file goes on to the prompt.
  zpty -d Z 2>/dev/null
  DIR=$TMP/t$(( ++NSTART )); mkdir -p $DIR/state
  print -r -- "source ${(q)PLUGIN}" > $DIR/.bashrc
  print -r -- 'PS1=PROMPT\>\ ' >> $DIR/.bashrc
  OUT="" RAW=""
  local -x HOME=$DIR XDG_STATE_HOME=$DIR/state TERM=xterm-256color PATH=/usr/local/bin:/usr/bin:/bin LC_ALL=C.UTF-8
  zpty Z $BASH_OLD --rcfile $DIR/.bashrc -i
  t_expect 'PROMPT> ' || { REASON="rc file did not keep going: $REASON"; return 1 }
  contains "$RAW" 'cli-agent: needs bash >= 4.4' || return 1
}

# `bash --noediting`: one line on stderr, nothing loaded.
test_noediting_refusal() {
  local out
  out=$($BASH --norc --noediting -i -c "source ${(q)PLUGIN}; echo AFTER; echo PV=\${CLI_AGENT_PLUGIN_VERSION-unset}" 2>&1)
  contains "$out" 'cli-agent: needs a line editor' || return 1
  contains "$out" 'AFTER' || return 1
  contains "$out" 'PV=unset' || return 1
}

# Non-interactive (scp, rsync, `bash -c`): nothing exported, nothing printed.
test_noninteractive_inert() {
  local out
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin $BASH -c "source ${(q)PLUGIN}; echo AFTER; echo PV=\${CLI_AGENT_PLUGIN_VERSION-unset}" 2>&1)
  is "$out" $'AFTER\nPV=unset' "non-interactive source" || return 1
}

# Sourcing spawns no process, and works with no cli-agent anywhere.
test_no_spawn_at_source() {
  t_start || return 1
  t_sync || return 1
  log_none '*' || return 1
  local out
  out=$(cd $TMP && env -i HOME=$TMP PATH=/usr/bin:/bin $BASH -c "source ${(q)PLUGIN} && echo sourced-ok" 2>&1)
  is "$out" sourced-ok "plain bash -c source" || return 1
  # Interactively, no fork/exec happens while the plugin is sourced. The
  # markers are openat() calls, so they show up in the trace.
  if (( $+commands[strace] )); then
    local d=$TMP/strace; mkdir -p $d
    print -r -- ": > $d/before; source ${(q)PLUGIN}; : > $d/after; exit" > $d/.bashrc
    HOME=$d TERM=xterm-256color zpty S strace -f -o $d/trace -e trace=execve,fork,vfork,clone,clone3,openat $BASH --rcfile $d/.bashrc -i
    local deadline=$(( EPOCHREALTIME + 5 ))
    while [[ ! -f $d/after ]] && (( EPOCHREALTIME < deadline )); do t_nap 2; done
    t_nap 20; zpty -d S 2>/dev/null
    local trace="$(<$d/trace)"
    if [[ $trace == *"$d/before"*"$d/after"* ]]; then
      local mid=${${trace#*"$d/before"}%%"$d/after"*}
      local -a spawns=(${(M)${(f)mid}:#*(execve|fork|clone)*})
      (( $#spawns == 0 )) || { REASON="process spawned while sourcing: ${(j:; :)spawns}"; return 1 }
    elif [[ $trace == *"Operation not permitted"* || -z $trace ]]; then
      print -- "     (strace unavailable here, skipped the fork check)"
    else
      REASON="strace trace lacks markers"; return 1
    fi
  fi
}

# The binary: $CLI_AGENT_BIN, else the repo's bin/cli-agent (dev), else
# cli-agent on PATH, as in zsh. Resolving it forks nothing.
test_binary_resolution() {
  local out
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin $BASH --norc -i -c "source ${(q)PLUGIN}; CLI_AGENT_BIN=/x/y _cli_agent_bin; echo \$REPLY" 2>/dev/null)
  is "$out" /x/y "CLI_AGENT_BIN" || return 1
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin $BASH --norc -i -c "source ${(q)PLUGIN}; _cli_agent_bin; echo \$REPLY" 2>/dev/null)
  if [[ -x $ROOT/bin/cli-agent ]]; then is "$out" $ROOT/bin/cli-agent "dev binary" || return 1
  else is "$out" cli-agent "PATH lookup" || return 1; fi
}

typeset -g MARK_MANUAL='✦ claude [manual] ❯'

# The SGR sequence that colours the marker. Readline prints the plugin's
# \[\e[1;38;5;Nm\] as it is; ble.sh re-renders the prompt and normalises the
# sequence to \e[0;1;38;5;Nm (plan A9 findings).
marker_colour() {
  if [[ -n $BLESH ]]; then print -r -- $'\e[0;1;38;5;'"${1:-208}m"
  else print -r -- $'\e[1;38;5;'"${1:-208}m"; fi
}

# Under ble.sh, agent mode mutes ble's own auto-complete and syntax
# highlighting, and off puts back exactly what the user had (plan A9: rows 1-8
# and 13 hold under ble.sh, and its auto-complete and highlighting are muted
# while on and restored exactly on off). The values are read the way ble reads
# them: the bleopt_* variable, with "" for an option left at its default.
test_ble_mutes_completion_and_highlighting() {
  [[ -n $BLESH ]] || return 0   # ble mode only
  t_start || return 1
  # the user's own settings, one of them non-default. The marker is printed by
  # the line itself: the prompt is already on screen, so waiting for it would
  # return before the line ran, and it would then run after the toggle.
  t_line 'bleopt complete_auto_complete=1; bleopt highlight_syntax=1; echo SET'
  t_expect 'SET' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  # while on, Enter sends to the agent, so the value is read through the test
  # widget, which runs a command without accepting the line
  t_ping 'echo "AC=[${bleopt_complete_auto_complete-}] HS=[${bleopt_highlight_syntax-}]"' || return 1
  t_expect 'AC=[] HS=[]' || return 1
  t_send $K_TOGGLE
  t_sync || return 1
  t_line 'echo "AC=[${bleopt_complete_auto_complete-}] HS=[${bleopt_highlight_syntax-}]"'
  t_expect 'AC=[1] HS=[1]' || return 1
}

# Row 1 under ble.sh: a key the plugin takes is put back exactly. The user's
# own binding on the mode key is read from ble's own keymap before and after a
# toggle on/off, and must be the same entry: ble.sh replaces readline, so the
# readline listing tests cannot see this.
test_ble_off_restores_user_binding() {
  [[ -n $BLESH ]] || return 0   # ble mode only
  t_start "CLI_AGENT_KEY_MODE='\\C-T'" || return 1
  # the user's own binding on the key the plugin is about to take (-f adds
  # the ble/widget/ prefix itself)
  t_line "ble-bind -m emacs -f 'keyseq:\\C-t' beginning-of-line; echo BOUND"
  t_expect 'BOUND' || return 1
  t_ping "_t_ble emacs '\\C-t'" || return 1
  t_expect 'BLEOK' || return 1
  local before=$(<$DIR/.bleentry)
  contains "$before" beginning-of-line "the user's ble binding before" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_sync || return 1
  t_ping "_t_ble emacs '\\C-t'" || return 1
  t_expect 'BLEOK' || return 1
  local after=$(<$DIR/.bleentry)
  is "$after" "$before" "the user's ble binding after off" || return 1
}

# /exit turns agent mode off the same way the toggle does, so ble's own
# auto-complete and highlighting come back: the next toggle-on then saves the
# user's values, not the emptied ones (review finding).
test_ble_exit_restores_options() {
  [[ -n $BLESH ]] || return 0   # ble mode only
  t_start || return 1
  # the user's own settings, read the way ble reads them
  t_line 'bleopt complete_auto_complete=1; echo "BEFORE AC=[${bleopt_complete_auto_complete-}] HS=[${bleopt_highlight_syntax-}]"'
  t_expect 'BEFORE AC=[1] HS=[1]' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line /exit
  t_sync || return 1
  t_line 'echo "AFTER AC=[${bleopt_complete_auto_complete-}] HS=[${bleopt_highlight_syntax-}]"'
  t_expect 'AFTER AC=[1] HS=[1]' || return 1
}

# The toggle turns agent mode on: the marker appears before the input, and the
# first toggle-on loads the backends and the backend's modes.
test_toggle_changes_marker() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  log_has "backends" || return 1
  log_has "modes | claude" || return 1
  # off restores the prompt exactly: no marker on the next prompt line
  t_send $K_TOGGLE
  t_sync || return 1
  lacks "$BEFORE" "$MARK_MANUAL" "marker after toggle off" || return 1
  # ... and PS1 is the theme's own again, byte for byte
  t_line 'echo "PS1=[$PS1]"'
  t_expect 'PS1=[PROMPT> ]' || return 1
}

# Shift+Tab cycles the backend's modes while agent mode is on (`cli-agent modes
# B`, loaded once and cached for the shell's life). The marker shows the mode.
test_shift_tab_cycles_modes() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  local m
  for m in acceptEdits plan auto manual; do
    t_send $K_STAB
    t_expect "✦ claude [$m] ❯" || return 1
  done
  log_count 'modes*'; is "$REPLY" 1 "modes calls" || return 1
}

# Off, Shift+Tab keeps its previous binding exactly: a canary bound before the
# plugin loads fires again, also after an on/off round trip.
test_shift_tab_off_keeps_original() {
  t_start '_t_orig() { printf "ORIG-STAB-%s\n" $((6*7)); }; bind -x "\"\e[Z\": _t_orig"' || return 1
  t_send $K_STAB
  t_expect "ORIG-STAB-42" || return 1
  t_send $K_TOGGLE; t_send $K_TOGGLE; t_sync || return 1
  t_send $K_STAB
  t_expect "ORIG-STAB-42" || return 1
}

# A macro binding is restored byte for byte too (bind -s shows it again).
test_shift_tab_off_restores_macro() {
  t_start 'bind "\"\e[Z\": \"STABMACRO\""' || return 1
  t_send $K_TOGGLE; t_send $K_TOGGLE; t_sync || return 1
  t_line 'bind -s | grep -F "\"\e[Z\":"'
  t_expect '"\e[Z": "STABMACRO"' || return 1
}

# Off, Shift+Tab calls nothing: no backends, no modes.
test_shift_tab_off_does_not_call_fake() {
  t_start || return 1
  t_send $K_STAB
  t_sync || return 1
  log_none '*' || return 1
}

# One installed backend: Alt+A says so and the marker stays.
test_alt_a_single_backend() {
  t_start '_t_orig() { printf "ORIG-ALTA-%s\n" $((6*7)); }; bind -x "\"\ea\": _t_orig"' || return 1
  t_send $K_ALTA
  t_expect "ORIG-ALTA-42" || return 1
  t_send $K_TOGGLE
  t_send $K_ALTA
  t_expect "only claude installed" || return 1
  t_expect "$MARK_MANUAL" || return 1
}

# Alt+A cycles the installed backends, skipping the missing ones, and switching
# backend resets the mode to the backend's default.
test_alt_a_cycles_installed_backends() {
  t_start "" "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\ngemini\tmissing\n' || return 1
  t_send $K_TOGGLE
  t_send $K_STAB   # claude: acceptEdits
  t_send $K_ALTA
  t_expect "✦ codex [suggest] ❯" || return 1
  t_send $K_ALTA
  t_expect "$MARK_MANUAL" || return 1   # switching backend resets to its default mode
  log_none 'modes | gemini' || return 1
}

# The marker goes right before the input after the prompt's last line, in
# place: the prompt being left is erased (cursor up its rows, clear to the end
# of the screen) and the new one is drawn on its row (A1 findings).
test_marker_in_place() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  # one row erased: the prompt being left, then the new prompt drawn there
  contains "$RAW" $'\e[1A\r\e[J' "erase of the prompt being left" || return 1
  # the colour is the default 208, bold, and does not leak onto typed text
  contains "$RAW" $'\e[1;38;5;208m' "marker colour" || return 1
  # the colour is reset right after the marker, so typed text is not coloured
  contains "$RAW" $'\e[1;38;5;208m'"$MARK_MANUAL "$'\e[0m' "marker colour reset" || return 1
  # a second toggle-on reuses the cached backends and modes
  t_send $K_TOGGLE; t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  log_count 'backends'; is "$REPLY" 1 "backends calls" || return 1
  log_count 'modes*'; is "$REPLY" 1 "modes calls" || return 1
}

test_marker_color_override() {
  t_start "CLI_AGENT_COLOR=33" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  contains "$RAW" "$(marker_colour 33)" "marker colour" || return 1
}

# A coloured theme prompt: the \[...\] regions are not printed, so they must
# not count as rows, or the erase would go too far up.
test_marker_in_place_coloured_prompt() {
  t_start "PS1='\\[\\e[1;32m\\]PROMPT> \\[\\e[0m\\]'" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  contains "$RAW" $'\e[1A\r\e[J' "erase of the prompt being left" || return 1
  lacks "$RAW" $'\e[2A' "erase of two rows for a one-row prompt" || return 1
}

# The half-typed line is kept across the toggle (the macro stashes it and
# restores it in the next readline call). Off, Enter runs it as usual.
test_toggle_keeps_the_typed_line() {
  t_start || return 1
  t_send 'echo KEPT'
  t_send $K_TOGGLE; t_send $K_TOGGLE
  t_line ''
  t_expect 'KEPT' || return 1
}

test_toggle_key_override() {
  t_start "CLI_AGENT_KEY_TOGGLE='\\C-g'" || return 1
  t_send $'\a'
  t_expect "$MARK_MANUAL" || return 1
  t_send $'\a'
  t_sync || return 1
  lacks "$BEFORE" "$MARK_MANUAL" "marker after toggle off" || return 1
}

# The toggle works in vi insert and command maps.
test_toggle_vi_maps() {
  t_start 'set -o vi' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send $'\e'          # command mode
  t_send $K_TOGGLE
  t_sync || return 1
  lacks "$BEFORE" "$MARK_MANUAL" "marker after toggle off in command mode" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
}

# The toggle key at a continuation prompt does nothing: the line stays, the
# command finishes normally with its full output, and agent mode stays off.
# Before the fix the macro stashed the line, accepted an empty continuation
# line (an extra empty line in the command), and the toggle fired late, after
# the command, erasing its output. PS2 is distinctive so the wait cannot match
# the primary prompt.
test_toggle_at_ps2_does_nothing() {
  t_start 'PS2="CONT> "' || return 1
  t_send 'echo "foo'
  t_send $K_ENTER
  t_expect 'CONT> ' || return 1
  t_send 'bar'
  t_nap 20
  t_send $K_TOGGLE
  t_show || return 1
  is "$SHOW_BUF" bar "the continuation line after the toggle" || return 1
  t_send '"'
  t_send $K_ENTER
  t_expect 'foo' || return 1
  t_expect 'bar' || return 1
  # the output between foo and bar is one newline: no empty continuation line
  is "$BEFORE" $'\n' "the output between foo and bar" || return 1
  t_expect 'PROMPT> ' || return 1
  # the toggle did not fire late: no marker, no backends call
  lacks "$BEFORE" "$MARK_MANUAL" "marker after the toggle at PS2" || return 1
  log_none 'backends*' || return 1
}

# With no PS2 of the user's own, bash's default "> " is kept: the continuation
# prompt is not left blank by the flag in front of it.
test_toggle_default_ps2_kept() {
  t_start || return 1
  t_send 'echo "foo'
  t_send $K_ENTER
  # the continuation prompt drawn is "> ": the flag prints nothing and bash's
  # default text follows it. The primary prompt was consumed by t_start and the
  # echoed line has no "> ", so this match is the PS2.
  t_expect '> ' || return 1
  t_send 'bar"'
  t_send $K_ENTER
  t_expect 'PROMPT> ' || return 1
  # and the variable itself ends with the default text
  t_line 'echo "PS2=[$PS2]"'
  t_expect 'PS2=[' || return 1
  t_expect '> ]' || return 1
}

# Right after a toggle at PS2, the toggle at the primary prompt still works.
test_toggle_at_ps2_then_primary() {
  t_start 'PS2="CONT> "' || return 1
  t_send 'echo "foo'
  t_send $K_ENTER
  t_expect 'CONT> ' || return 1
  t_send $K_TOGGLE
  t_send '"'
  t_send $K_ENTER
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
}

# Enter in agent mode still sends after a toggle at PS2: the accept chord was
# put back.
test_toggle_at_ps2_enter_still_sends() {
  t_start 'PS2="CONT> "' || return 1
  t_send 'echo "foo'
  t_send $K_ENTER
  t_expect 'CONT> ' || return 1
  t_send $K_TOGGLE
  t_send '"'
  t_send $K_ENTER
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
}

# A user's own PS2 text still shows, with the flag in front of it.
test_toggle_user_ps2_kept() {
  t_start 'PS2="cont> "' || return 1
  t_send 'echo "foo'
  t_send $K_ENTER
  t_expect 'cont> ' || return 1
  t_send 'bar'
  t_send $K_TOGGLE
  t_show || return 1
  is "$SHOW_BUF" bar "the continuation line after the toggle" || return 1
  t_send '"'
  t_send $K_ENTER
  t_expect 'foo' || return 1
  t_expect 'bar' || return 1
  t_expect 'PROMPT> ' || return 1
}

# Ctrl+C at PS2, then the toggle works at the primary prompt: the flag is
# cleared by the prompt hook after the interrupt.
test_toggle_after_ctrl_c_at_ps2() {
  t_start 'PS2="CONT> "' || return 1
  t_send 'echo "foo'
  t_send $K_ENTER
  t_expect 'CONT> ' || return 1
  t_send $K_CTRLC
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
}

# A theme that re-sets PS1 at each prompt (starship and the like) keeps the
# marker: its PS1 becomes the base, and the marker is appended to it. Like
# starship, the theme prepends its own PROMPT_COMMAND entry.
test_theme_resets_ps1() {
  t_start "" "PROMPT_COMMAND=\"PS1='PROMPT> THEME> '; \$PROMPT_COMMAND\"" || return 1
  t_send $K_TOGGLE
  t_expect "PROMPT> THEME> $MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_sync || return 1
  lacks "$BEFORE" "$MARK_MANUAL" "marker after toggle off" || return 1
  contains "$BEFORE" "PROMPT> THEME> " "the theme's prompt after toggle off" || return 1
}

# A missing binary: one line, and agent mode stays off.
test_missing_binary_shows_one_line() {
  t_start "" "" CLI_AGENT_BIN=/nonexistent/cli-agent || return 1
  t_send $K_TOGGLE
  t_expect "cli-agent: cannot run '/nonexistent/cli-agent backends'" || return 1
  t_sync || return 1
  lacks "$BEFORE" "$MARK_MANUAL" "marker without a binary" || return 1
}

# Prepares a cached signature (the daemon writes keymap-bash.sig) before the
# plugin loads.
typeset -g SIG_ARG='mkdir -p $XDG_STATE_HOME/cli-agent; printf "%s\n" abc123def456 > $XDG_STATE_HOME/cli-agent/keymap-bash.sig'
typeset -g KEYNOTE='cli-agent doctor'

test_key_conflict_notice_once_per_signature() {
  t_start "$SIG_ARG" || return 1
  t_send $K_TOGGLE
  # the notice comes above the prompt, so before the marker
  t_expect "$KEYNOTE" || { REASON="no notice on first toggle-on: $REASON"; return 1 }
  t_expect "$MARK_MANUAL" || return 1
  local warned=$DIR/state/cli-agent/keymap-bash.warned
  [[ $(<$warned) == abc123def456 ]] || { REASON="warned file: $(<$warned)"; return 1 }
  # the same signature never warns again, on or off
  t_send $K_TOGGLE; t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  lacks "$BEFORE" "$KEYNOTE" "second toggle-on, same signature" || return 1
  # a new signature warns once more
  printf '%s\n' 0123456789ab > $DIR/state/cli-agent/keymap-bash.sig
  t_send $K_TOGGLE; t_send $K_TOGGLE
  t_expect "$KEYNOTE" || { REASON="no notice for a new signature: $REASON"; return 1 }
  t_expect "$MARK_MANUAL" || return 1
  [[ $(<$warned) == 0123456789ab ]] || { REASON="warned file: $(<$warned)"; return 1 }
}

test_key_conflict_silent_when_none_or_missing() {
  t_start 'mkdir -p $XDG_STATE_HOME/cli-agent; printf "%s\n" none > $XDG_STATE_HOME/cli-agent/keymap-bash.sig' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_ping || return 1
  lacks "$BEFORE" "$KEYNOTE" "signature none" || return 1
  # "none" is recorded, so a conflict that comes back warns again
  [[ $(<$DIR/state/cli-agent/keymap-bash.warned) == none ]] || { REASON="none not recorded"; return 1 }
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_ping || return 1
  lacks "$BEFORE" "$KEYNOTE" "no cache at all" || return 1
  [[ ! -e $DIR/state/cli-agent/keymap-bash.warned ]] || { REASON="warned written without a cache"; return 1 }
}

# ---- Enter sends to the agent ---------------------------------------------------

# Enter while on sends the line to `ask --stdin --backend B --mode M`, with the
# message on stdin and never as a shell command.
test_enter_sends_to_the_agent() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | msg=hello' || return 1
}

# A multi-line line arrives whole: the newline inserted by Ctrl+J is part of
# the message on stdin, not a second turn.
test_multiline_arrives_whole() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send one
  t_send $K_CTRLJ
  t_send two
  t_line ''
  t_expect "REPLY:one" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | msg=one\ntwo' || return 1
  log_count 'ask*' || return 1
  is "$REPLY" 1 "asks" || return 1
}

# Every ask names this tab: CLI_AGENT_TAB=<shell pid>:<tty path>, the form
# internal/cli/tabenv.go accepts (plainTabID).
test_enter_sets_the_tab() {
  t_start "" "" FAKE_LOG_TAB=1 || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  log_calls
  local call=${(M)reply:#ask*msg=hello}
  [[ -n $call ]] || { REASON="no ask call: ${(j:; :)${(qqqq)reply}}"; return 1 }
  local tab=${${(M)${(s: | :)call}:#tab=*}#tab=}
  [[ $tab == <->:* ]] || { REASON="CLI_AGENT_TAB=${(qqqq)tab}, want <pid>:<tty>"; return 1 }
  # the tty is looked up once and cached
  t_expect "$MARK_MANUAL" || return 1
  t_line again
  t_expect "REPLY:again" || return 1
  log_calls
  local call2=${(M)reply:#ask*msg=again}
  [[ ${${(M)${(s: | :)call2}:#tab=*}#tab=} == $tab ]] || { REASON="tab changed between asks"; return 1 }
}

# The last command line and its status go with the first ask after a command
# ran, as in zsh (_cli_agent_ran); later asks carry neither.
test_enter_passes_the_last_command_once() {
  t_start || return 1
  t_line true
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m1
  t_expect "REPLY:m1" || return 1
  t_expect "$MARK_MANUAL" || return 1
  t_line m2
  t_expect "REPLY:m2" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=true:0 | msg=m1' || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | msg=m2' || return 1
  # a failing command is reported with its status
  t_send $K_TOGGLE
  t_sync || return 1
  lacks "$BEFORE" "$MARK_MANUAL" "marker after toggle off" || return 1
  t_line false
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m3
  t_expect "REPLY:m3" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=m3' || return 1
}

# The first prompt of a new shell has the history file's last line already in
# `history 1`: it never ran here, so the first ask carries no last command.
test_enter_first_prompt_has_no_last_command() {
  # A HISTFILE that already holds a line: bash loads it at the first prompt,
  # so `history 1` is that line before any command ran here. The rc file
  # writes it, as a user's history file exists before the shell starts.
  t_start "printf '%s\\n' 'echo OLD-CMD' > \$HISTFILE" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | msg=hello' || return 1
  log_none 'ask*last=*' || return 1
}

# A repeated command is reported even when HISTCONTROL drops it from history
# (ignoredups, ignoreboth: Ubuntu's default): `history 1` does not change, but
# the PS0 counter sees the run, so the ask after it still carries the command.
# Runs `false` twice with an ask after each; both asks carry false:1.
_t_repeated_command() { # histcontrol
  t_start "HISTCONTROL=$1" || return 1
  t_line false
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m1
  t_expect "REPLY:m1" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=m1' || return 1
  # the same command again: `history 1` stays "false", the counter moves. The
  # toggle and the test widget add no history entry, so the two runs are
  # adjacent and HISTCONTROL drops the second.
  t_send $K_TOGGLE
  t_ping true || return 1
  t_line false
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m2
  t_expect "REPLY:m2" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=m2' || return 1
}

test_enter_reports_repeated_command() { _t_repeated_command ignoredups }
test_enter_reports_repeated_command_ignoreboth() { _t_repeated_command ignoreboth }

# An empty Enter runs no command, so the next ask carries nothing new: the
# counter must not move for a blank line.
test_enter_empty_line_reports_nothing() {
  t_start 'HISTCONTROL=ignoredups' || return 1
  t_line false
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m1
  t_expect "REPLY:m1" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=m1' || return 1
  # off, an empty Enter, on again: no command ran in between
  t_send $K_TOGGLE
  t_ping true || return 1
  t_line ''
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m2
  t_expect "REPLY:m2" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | msg=m2' || return 1
  log_none 'ask*last=*msg=m2' || return 1
}

# A user's own PS0 text stays in front of the counter, and the counter still
# counts: a repeated command is reported.
test_enter_user_ps0_kept() {
  t_start 'PS0="[run] "; HISTCONTROL=ignoredups' || return 1
  t_line false
  t_expect '[run] ' || return 1
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m1
  t_expect "REPLY:m1" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=m1' || return 1
  t_send $K_TOGGLE
  t_ping true || return 1
  t_line false
  t_expect '[run] ' || return 1
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m2
  t_expect "REPLY:m2" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=m2' || return 1
}

# With promptvars off, PS0/PS2 are not installed: bash would print the text
# literally. Nothing literal is printed, and the history comparison still
# reports a command as before.
test_enter_promptvars_off_no_literal() {
  t_start 'shopt -u promptvars' || return 1
  t_line false
  t_expect 'PROMPT> ' || return 1
  lacks "$BEFORE" '_cli_agent_nil' "PS0 text printed literally" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line m1
  t_expect "REPLY:m1" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=m1' || return 1
}

# Sourcing the plugin twice leaves one copy of the counter in PS0 and one copy
# of the flag in PS2.
test_enter_ps0_not_duplicated() {
  t_start || return 1
  t_line 'echo HAS=$( [[ $PS0 == *_cli_agent_cmds++* ]] && echo yes || echo no )'
  t_expect 'HAS=yes' || return 1
  t_line 'echo HAS2=$( [[ $PS2 == *_cli_agent_ps2=1* ]] && echo yes || echo no )'
  t_expect 'HAS2=yes' || return 1
  t_line "a=\$PS0; b=\$PS2; source ${(q)PLUGIN}; [[ \$PS0 == \"\$a\" && \$PS2 == \"\$b\" ]] && echo SAME || echo DIFF"
  t_expect 'SAME' || return 1
}

# A blank line does nothing: no ask, no shell command, the prompt comes back.
test_enter_blank_line_does_nothing() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line ''
  t_expect "$MARK_MANUAL" || return 1
  log_none 'ask*' || return 1
}

# The keys Enter uses are private and free: bash's own \C-x\C-e
# (edit-and-execute-command) still works, on and off.
test_enter_keeps_bash_default_keys() {
  t_start || return 1
  t_ping 'bind -p | grep -c "\\\\C-x\\\\C-e.: edit-and-execute-command"' || return 1
  t_expect '1' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_ping 'bind -p | grep -c "\\\\C-x\\\\C-e.: edit-and-execute-command"' || return 1
  t_expect '1' || return 1
}

# The line goes to the agent, not to bash's history.
test_enter_line_not_in_history() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_expect 'PROMPT> ' || return 1
  t_line 'echo H=$(history 1)'
  t_expect 'H=' || return 1
  lacks "$BEFORE" 'hello' "the sent line in history" || return 1
}

# $? after a turn is the status before it: the turn is not a command.
test_enter_keeps_the_status() {
  t_start || return 1
  t_line false
  t_expect 'PROMPT> ' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_expect 'PROMPT> ' || return 1
  t_line 'echo ST=$?'
  t_expect 'ST=1' || return 1
}

# Ctrl+C during a reply stops it (ask exits 130) and gives a fresh agent line.
test_enter_ctrl_c_stops_the_reply() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line slow
  t_expect 'WAITING' || return 1
  t_send $K_CTRLC
  t_expect 'INTERRUPTED' || return 1
  t_expect "$MARK_MANUAL" || return 1
  # the shell survived and still sends
  t_line hello
  t_expect "REPLY:hello" || return 1
}

# Keys typed during a reply are thrown away: they run nothing and reach no AI.
test_enter_discards_type_ahead() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line stream
  t_expect 'PART1' || return 1
  t_line 'touch $HOME/canary'
  t_line 'echo TYPED$((0))'
  : > $DIR/state/release
  t_expect 'DONE' || return 1
  t_expect "$MARK_MANUAL" || return 1
  [[ ! -e $DIR/canary ]] || { REASON="a key typed during the reply ran"; return 1 }
  lacks "$BEFORE" 'TYPED0' "a key typed during the reply" || return 1
  log_none 'ask*TYPED*' || return 1
}

# Shell metacharacters in the message arrive verbatim and never run.
test_enter_metacharacters_verbatim() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line 'echo hi; touch $HOME/canary $(touch $HOME/canary2) | cat'
  t_expect 'REPLY:echo hi; touch $HOME/canary $(touch $HOME/canary2) | cat' || return 1
  [[ ! -e $DIR/canary && ! -e $DIR/canary2 ]] || { REASON="the message ran as a shell command"; return 1 }
}

# ---- slash commands -------------------------------------------------------------

# /new resets the conversation (cli-agent reset --backend B), then warms it.
test_slash_new_resets() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line /new
  t_expect "new conversation" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_has "reset | --backend | claude" || return 1
  log_none 'ask*' || return 1
}

# /resume lists the conversations (cli-agent resume --backend B), and does not
# warm: the conversation is already there.
test_slash_resume_lists() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  t_line /resume
  t_expect "FAKE-RESUME --backend claude" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_has "resume | --backend | claude" || return 1
  log_none 'ask*' || return 1
  log_count 'warm*'; is "$REPLY" 1 "warm calls after a plain /resume" || return 1
}

# /resume N switches to conversation N, then warms it: resume first, then warm.
test_slash_resume_n_rewarms() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  t_line "/resume 2"
  t_expect "FAKE-RESUME --backend claude 2" || return 1
  local deadline=$(( EPOCHREALTIME + 2 ))
  while (( EPOCHREALTIME < deadline )); do log_count 'warm*'; (( REPLY >= 2 )) && break; t_nap 5; done
  log_calls
  local -a seq=(${(M)reply:#(resume|warm)*})
  is "${(j:;:)seq}" "warm | --backend | claude | --mode | manual;resume | --backend | claude | 2;warm | --backend | claude | --mode | manual" "call order" || return 1
  log_none 'ask*' || return 1
}

# /new resets first, then a fresh warm process for the new conversation.
test_slash_new_rewarms() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  t_line /new
  t_expect "new conversation" || return 1
  local deadline=$(( EPOCHREALTIME + 2 ))
  while (( EPOCHREALTIME < deadline )); do log_count 'warm*'; (( REPLY >= 2 )) && break; t_nap 5; done
  log_calls
  local -a seq=(${(M)reply:#(reset|warm)*})
  is "${(j:;:)seq}" "warm | --backend | claude | --mode | manual;reset | --backend | claude;warm | --backend | claude | --mode | manual" "call order" || return 1
}

# /exit leaves agent mode: the marker goes and the line runs as a shell command.
test_slash_exit_leaves() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line /exit
  t_sync || return 1
  # the prompt drawn after /exit carries no marker
  t_expect 'PROMPT> ' || return 1
  lacks "$BEFORE" "$MARK_MANUAL" "marker after /exit" || return 1
  t_line 'echo h$((0))i'
  t_expect "h0i" || return 1
  log_none 'ask*' || return 1
  # the agent-mode keys are restored too: Ctrl+J is accept-line again
  t_send 'echo N$((0))L3'
  t_send $K_CTRLJ
  t_expect 'N0L3' || return 1
}

# /exit leaves the output above it alone: it turns agent mode off and lets the
# shell draw the next prompt, as zsh does. A redraw here would move up the
# prompt's rows and clear to the end of the screen, taking the user's earlier
# output with it (review major 2). The send's own erase of the bare prompt row
# is the only clear-to-end on this path.
test_slash_exit_keeps_output() {
  t_start "PS1='TOP\\nPROMPT> '" || return 1
  t_line 'echo KEEPME'
  t_expect KEEPME || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  local n=${#RAW}
  t_line /exit
  t_sync || return 1
  local after=${RAW:$n}
  # readline erases the prompt being left with clear-to-end; ble.sh clears
  # through its own prompt code instead, so that count is readline-only.
  if [[ -z $BLESH ]]; then
    local rest=$after clears=0
    while [[ $rest == *$'\e[J'* ]]; do rest=${rest#*$'\e[J'}; (( clears++ )); done
    is $clears 1 "clear-to-end after /exit" || return 1
  fi
  # the prompt drawn after /exit carries no marker. The echoed /exit line does
  # (it is the agent prompt line reprinted with the message), so the count is
  # exactly one: a second one would be a redrawn agent prompt.
  local rest2=$after nm=0
  while [[ $rest2 == *"$MARK_MANUAL"* ]]; do rest2=${rest2#*"$MARK_MANUAL"}; (( nm++ )); done
  is $nm 1 "markers after /exit (the echoed line only)" || return 1
}

# /agent and /mode list, switch and report errors with zsh's wording.
test_slash_agent_and_mode() {
  t_start "" "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\ngemini\tmissing\n' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line '/agent codex'
  t_expect "✦ codex [suggest] ❯" || return 1
  t_line '/agent gemini'
  t_expect "gemini is not installed" || return 1
  t_expect "✦ codex [suggest] ❯" || return 1
  t_line '/agent bogus'
  t_expect "unknown backend: bogus" || return 1
  t_expect "✦ codex [suggest] ❯" || return 1
  t_line '/mode full-auto'
  t_expect "✦ codex [full-auto] ❯" || return 1
  t_line '/mode plan'
  t_expect "unknown mode for codex: plan" || return 1
  t_expect "✦ codex [full-auto] ❯" || return 1
  t_line '/mode'
  t_expect "modes: suggest auto-edit full-auto" || return 1
  t_expect "✦ codex [full-auto] ❯" || return 1
  t_line '/agent'
  t_expect "backends: claude codex" || return 1
  t_expect "✦ codex [full-auto] ❯" || return 1
  t_line '/agent claude'
  t_expect "$MARK_MANUAL" || return 1
  log_none 'ask*' || return 1
}

# Ctrl+J is not Enter: in agent mode it inserts a newline (spec row 6), so the
# line stays in the buffer and nothing is sent. Enter still sends it.
test_slash_ctrl_j_inserts_newline() {
  t_start "" "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\n' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send "/agent$K_CTRLJ"
  t_send x
  t_show || return 1
  is "$SHOW_BUF" $'/agent\nx' "line buffer" || return 1
  log_none 'ask*' || return 1
  # Enter sends the line: the trailing newline is trimmed, so /agent runs.
  t_clear || return 1
  t_line /agent
  t_expect "backends: claude codex" || return 1
  log_none 'ask*' || return 1
}

# /help lists the keys and the commands.
test_slash_help() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line /help
  t_expect "Shift+Tab" || return 1
  t_expect "/new" || return 1
  log_none 'ask*' || return 1
}

# Under ble.sh the message a slash command queues is shown at once, above the
# prompt, not held until the next shell command. The redraw the send does first
# (ble/prompt/clear) empties ble's prompt hash, so ble reruns PROMPT_COMMAND at
# the repaint after the widget returns, and _cli_agent_precmd flushes the queue
# there (review finding; probe: a widget that only queues shows nothing, one
# that queues and redraws shows the message, flushed from _cli_agent_precmd).
test_ble_help_shows_at_once() {
  [[ -n $BLESH ]] || return 0   # ble mode only
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line /help
  # no further key is sent: the help text must arrive on its own
  t_expect "Shift+Tab" || return 1
  t_expect "/new" || return 1
  log_none 'ask*' || return 1
}

# Any other /x goes to the AI unchanged.
test_unknown_slash_goes_to_ai() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line '/review this'
  t_expect "REPLY:/review this" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | msg=/review this' || return 1
}

# !cmd runs as a shell command and stays in agent mode: it goes through accept,
# so it enters history, sets $? and becomes the last command.
test_bang_runs_shell_command() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line '!echo x$((1+1))'
  t_expect "x2" || return 1
  t_expect "$MARK_MANUAL" || return 1
  log_none 'ask*' || return 1
  t_line '!false'
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  log_has 'ask | --stdin | --backend | claude | --mode | manual | last=false:1 | msg=hello' || return 1
}

# Toggle-on warms the backend: the first message doesn't pay the start-up.
test_toggle_prewarms() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
}

# /agent NAME warms the new backend.
test_slash_agent_prewarms() {
  t_start "" "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\n' || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line '/agent codex'
  t_expect "✦ codex [suggest] ❯" || return 1
  wait_log "warm | --backend | codex | --mode | suggest" || return 1
}

# Warm is detached and silent: no job-control notice, nothing printed later.
test_warm_silent() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  t_ping || return 1   # a round trip that works while agent mode is on
  lacks "$RAW" '[1] ' "job-control notice" || return 1
  lacks "$RAW" 'Done(' "job-control notice" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  lacks "$BEFORE" 'warm' "warm output" || return 1
}

# CLI_AGENT_NO_WARM=1 stops the warm calls.
test_no_warm_opt_out() {
  t_start "" "" CLI_AGENT_NO_WARM=1 || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello; t_expect "REPLY:hello" || return 1
  log_count 'warm*'; is "$REPLY" 0 "warm calls with CLI_AGENT_NO_WARM=1" || return 1
}
# ---- agent-mode history ---------------------------------------------------------

# Up/Down walk the agent's own history while on, never the shell's; the file is
# the shared one (0600 in a 0700 dir), and the draft line comes back after the
# newest entry.
test_history_kept_apart() {
  t_start || return 1
  t_line 'echo f$((0))irst'
  t_expect "f0irst" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line zqhello
  t_expect "REPLY:zqhello" || return 1
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_TOGGLE
  t_expect 'PROMPT> ' || return 1
  t_line 'history; echo D$((0))ONE'
  t_expect "D0ONE" || return 1
  contains "$BEFORE" 'echo f$((0))irst' "history output" || return 1
  lacks "$BEFORE" zqhello "history output" || return 1
  local hf=$DIR/state/cli-agent/history
  [[ -f $hf ]] || { REASON="no agent history file $hf"; return 1 }
  is "$(<$hf)" zqhello "history file" || return 1
  is "$(zstat -o +mode $hf)" "0100600" "history file mode" || return 1
  is "$(zstat -o +mode $DIR/state/cli-agent)" "040700" "history dir mode" || return 1
}

# The file keeps the last 1000 entries.
test_history_capped_at_1000() {
  t_start || return 1
  mkdir -p $DIR/state/cli-agent
  print -l old{1..1005} > $DIR/state/cli-agent/history
  chmod 600 $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line newest
  t_expect "REPLY:newest" || return 1
  local -a lines=("${(@f)$(<$DIR/state/cli-agent/history)}")
  is "$#lines" 1000 "history lines" || return 1
  is "$lines[1]" old7 "oldest kept" || return 1
  is "$lines[-1]" newest "newest" || return 1
  # the trim keeps the mode and leaves no temp file behind
  is "$(zstat -o +mode $DIR/state/cli-agent/history)" "0100600" "history file mode after a trim" || return 1
  local -a leftovers=($DIR/state/cli-agent/history.*(N))
  is "$#leftovers" 0 "temp files after a trim" || return 1
}

# Up/Down recall the agent history, escapes unescaped; off, Up is the shell's
# own history again.
test_up_down_recall_agent_history() {
  t_start 'history -s "echo shellhist"' || return 1
  mkdir -p $DIR/state/cli-agent
  print -rl old1 'old2\nsecond line' > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send draft
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" $'old2\nsecond line' "newest entry" || return 1
  t_send $K_UP; t_show || return 1   # cursor is at the end: moves up a line first
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" old1 "older entry" || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" old1 "at the oldest entry" || return 1
  t_send $K_DOWN; t_show || return 1
  is "$SHOW_BUF" $'old2\nsecond line' "down again" || return 1
  t_send $K_DOWN; t_send $K_DOWN; t_show || return 1
  is "$SHOW_BUF" draft "the draft line" || return 1
  # Off: Up is the shell's own history again.
  t_clear || return 1
  t_send $K_TOGGLE
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" "echo shellhist" "shell history when off" || return 1
}

# The history position goes back to the newest entry at the start of every
# line, as in zsh: an abandoned walk (Ctrl+C) must not leave the index behind.
test_history_position_resets_on_new_line() {
  t_start || return 1
  mkdir -p $DIR/state/cli-agent
  print -rl old1 old2 old3 > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_UP; t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" old2 "two entries up" || return 1
  t_send $K_CTRLC
  t_expect "$MARK_MANUAL" || return 1
  t_send mydraft
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" old3 "newest entry after a new line" || return 1
  t_send $K_DOWN; t_show || return 1
  is "$SHOW_BUF" mydraft "the draft line comes back" || return 1
}

# Cycling the mode or the backend mid-walk keeps the draft: those keys accept an
# empty line and restore the buffer, so the line has not ended (zsh keeps it).
test_mode_cycle_keeps_history_draft() {
  t_start || return 1
  mkdir -p $DIR/state/cli-agent
  print -rl old1 old2 old3 > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send mydraft
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" old3 "newest entry" || return 1
  t_send $K_STAB
  t_send $K_DOWN; t_show || return 1
  is "$SHOW_BUF" mydraft "the draft survives a mode cycle" || return 1
}

# The file format is shared: a zsh-written entry is readable here, and a
# bash-written one is readable by zsh.
test_history_cross_shell() {
  t_start || return 1
  mkdir -p $DIR/state/cli-agent
  print -r -- "source ${(q)PLUGIN_ZSH}; _cli_agent_hist_add 'zq a\\b'; _cli_agent_hist_add \$'zq two\nlines'" > $DIR/zwrite.zsh
  XDG_STATE_HOME=$DIR/state zsh -f $DIR/zwrite.zsh || { REASON="zsh could not write"; return 1 }
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" $'zq two\nlines' "zsh-written entry read by bash" || return 1
  t_send $K_UP; t_send $K_UP; t_show || return 1   # the first moves up a line
  is "$SHOW_BUF" 'zq a\b' "zsh-written escaped entry read by bash" || return 1
  # bash writes; zsh reads it back. The entry has a backslash, a newline and a
  # literal backslash-n, so the write-side escaping is pinned too.
  t_clear || return 1
  t_send 'zq a\b'
  t_send $K_CTRLJ
  t_send 'zq c\nd'
  t_line ''
  t_expect "REPLY:zq a" || return 1
  t_expect "$MARK_MANUAL" || return 1
  # the raw file: one line, backslash doubled, newline as \n, literal \n kept
  local raw
  raw=$(<$DIR/state/cli-agent/history)
  contains "$raw" 'zq a\\b\nzq c\\nd' "raw history file" || return 1
  print -r -- "source ${(q)PLUGIN_ZSH}; _cli_agent_hist_load; print -rl -- \${_cli_agent_hist[@]}" > $DIR/zread.zsh
  local out
  out=$(XDG_STATE_HOME=$DIR/state zsh -f $DIR/zread.zsh) || { REASON="zsh could not read"; return 1 }
  contains "$out" 'zq a\b' "bash-written entry read by zsh" || return 1
  contains "$out" $'zq a\\b\nzq c\\nd' "bash-written escaped entry read by zsh" || return 1
  contains "$out" $'zq two\nlines' "zsh-written entry read by zsh" || return 1
}

# Two shells appending at once: no entry is corrupted (losing one under the
# race is allowed, plan §11 item 17).
test_history_two_shells_append() {
  t_start || return 1
  # both shells are already at the cap, so both appends trim
  mkdir -p $DIR/state/cli-agent
  print -l seed{1..1000} > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  zpty Z2 env HOME=$DIR XDG_STATE_HOME=$DIR/state TERM=xterm-256color \
    FAKE_LOG=$FAKE_LOG CLI_AGENT_BIN=$TMP/fakebin/cli-agent \
    PATH=$TMP/fakebin:/usr/local/bin:/usr/bin:/bin LC_ALL=C.UTF-8 \
    $BASH --rcfile $DIR/.bashrc -i
  PTY=Z2
  t_expect 'PROMPT> ' || { PTY=Z; REASON="second shell did not start: $REASON"; return 1 }
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || { PTY=Z; return 1 }
  # both send at once, before either is read
  zpty -w -n Z  'race-one'$'\r'
  zpty -w -n Z2 'race-two'$'\r'
  PTY=Z
  t_expect "REPLY:race-one" || return 1
  PTY=Z2
  t_expect "REPLY:race-two" || { PTY=Z; return 1 }
  PTY=Z
  zpty -d Z2 2>/dev/null
  local -a lines=("${(@f)$(<$DIR/state/cli-agent/history)}")
  local l
  for l in "${lines[@]}"; do
    [[ $l == race-one || $l == race-two || $l == seed<-> ]] || { REASON="corrupted entry ${(qqqq)l}"; return 1 }
  done
  (( $#lines <= 1000 )) || { REASON="$#lines lines, over the cap" ; return 1 }
  # Both appends must be there: the seed lines make a bare count useless, so
  # look for each race entry and for no leftover temp file.
  local -a have=(${(M)lines:#race-*})
  (( ${#have} == 2 )) || { REASON="race entries kept: ${(j:, :)have}"; return 1 }
  local -a tmp=(${(f)$(ls -a $DIR/state/cli-agent 2>/dev/null | grep '^history\.tmp\.')})
  (( ${#tmp} == 0 )) || { REASON="leftover temp file: ${(j:, :)tmp}"; return 1 }
}

# ---- newline --------------------------------------------------------------------

# Ctrl+J inserts a newline while on.
test_ctrl_j_inserts_newline() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send one
  t_send $K_CTRLJ
  t_send two
  t_show || return 1
  is "$SHOW_BUF" $'one\ntwo' "line buffer" || return 1
}

# Alt+Enter inserts a newline while on.
test_alt_enter_inserts_newline() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send one
  t_send $'\e\r'
  t_send two
  t_show || return 1
  is "$SHOW_BUF" $'one\ntwo' "line buffer" || return 1
}

# Ctrl+J inserts a newline at the point, and the point is a character offset:
# non-ASCII text before it must not shift the newline (bash 4.4 counts bytes in
# READLINE_POINT, bash 5.2 counts characters).
test_ctrl_j_newline_after_multibyte() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send 'ééab'
  t_send $'\e[D\e[D'   # two left arrows: the point sits after the two é
  t_send $K_CTRLJ
  t_send X
  t_show || return 1
  is "$SHOW_BUF" $'éé\nXab' "line buffer" || return 1
}

# Up inside a multi-line buffer moves the point a line, keeping the column;
# with non-ASCII text on the line the column must still be a character count.
test_up_moves_within_multiline_multibyte() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send 'ééab'
  t_send $K_CTRLJ
  t_send X
  t_send $K_UP
  t_send Y
  t_show || return 1
  is "$SHOW_BUF" $'éYéab\nX' "line buffer" || return 1
}

# Down inside a multi-line buffer moves the cursor down a line, as Up moves it
# up, keeping the column (zsh's .up-line/.down-line do the same). The multibyte
# text before the cursor is what makes the offset arithmetic matter. The cursor
# starts on the first line, so this is the only test that runs
# _cli_agent_hist_line_down.
test_down_moves_within_multiline_multibyte() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send 'ééab'
  t_send $K_CTRLJ
  t_send 'XY'
  t_send $K_UP
  t_send $K_UP
  t_send Z
  t_send $K_DOWN
  t_send W
  t_show || return 1
  is "$SHOW_BUF" $'ééZab\nXYW' "line buffer" || return 1
}

# Off, Ctrl+J is accept-line again: the line runs as a shell command.
test_newline_off_unchanged() {
  t_start || return 1
  t_send 'echo N$((0))L2'
  t_send $K_CTRLJ
  t_expect 'N0L2' || return 1
}

t_run_tests "bash" "${1-}"
