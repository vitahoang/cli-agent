#!/usr/bin/env zsh
# zpty-driven tests for shell/cli-agent.zsh.
#
#   zsh shell/test/run.zsh            run every test
#   zsh shell/test/run.zsh PATTERN    run tests whose name matches *PATTERN*
#
# Each test starts a fresh interactive `zsh -d -i` in a pseudo-terminal with a
# throw-away ZDOTDIR/HOME, a fake `cli-agent` (shell/test/fake-cli-agent) that
# logs its calls, and the plugin sourced from the repo root. Keys are written
# to the pty and the output is read back with timeouts.
emulate -R zsh
typeset -g ROOT=${0:A:h:h:h}
source $ROOT/shell/test/pty.zsh
typeset -g PLUGIN=$ROOT/cli-agent.plugin.zsh
typeset -g REAL_HOME=$HOME
typeset -g TMP=$(mktemp -d ${TMPDIR:-/tmp}/cli-agent-zsh-test.XXXXXX)
trap 'zpty -d Z 2>/dev/null; rm -rf -- $TMP' EXIT
mkdir -p $TMP/fakebin
typeset -g DIR="" FAKE_LOG="" CMDOUT=""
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
  cat > $DIR/.zshrc <<EOF
PS1='PROMPT> '
HISTFILE=$DIR/zhist HISTSIZE=100 SAVEHIST=100
_t_show() { zle -M "SHOW PD<\$PREDISPLAY> BUF<\$BUFFER> RH<\${(j:|:)region_highlight}> HL<\${ZSH_HIGHLIGHT_HIGHLIGHTERS-unset}> AS<\${+_ZSH_AUTOSUGGEST_DISABLED}> PO<\$POSTDISPLAY> END" }
zle -N _t_show
bindkey -M emacs '^Xs' _t_show; bindkey -M viins '^Xs' _t_show; bindkey -M vicmd '^Xs' _t_show
_t_eofstate() { zle -M "EOF IE<\${options[ignore_eof]}> N<\${#_cli_agent_eof_orig}> B<\$(bindkey -M emacs '^D')> END" }
zle -N _t_eofstate
bindkey -M emacs '^Xe' _t_eofstate
_t_zx() { print -r -- "ST=\$?" > $DIR/exitst }
zshexit_functions+=(_t_zx)
$before
source ${(q)PLUGIN}
$after
EOF
  # zpty must run in this shell (not a subshell), so the child's environment
  # is set with function-local exports.
  local -x ZDOTDIR=$DIR HOME=$DIR XDG_STATE_HOME=$DIR/state TERM=xterm-256color \
    FAKE_LOG=$FAKE_LOG CLI_AGENT_BIN=$TMP/fakebin/cli-agent \
    PATH=$TMP/fakebin:/usr/local/bin:/usr/bin:/bin LC_ALL=C.UTF-8
  local -x FAKE_BACKENDS CLI_AGENT_KEY_TOGGLE CLI_AGENT_KEY_MODE CLI_AGENT_KEY_BACKEND CLI_AGENT_COLOR
  unset FAKE_BACKENDS CLI_AGENT_KEY_TOGGLE CLI_AGENT_KEY_MODE CLI_AGENT_KEY_BACKEND CLI_AGENT_COLOR
  local a; for a in "$@"; do local -x "$a"; done
  zpty Z zsh -d -i
  t_expect 'PROMPT> ' || { REASON="shell did not start: $REASON"; return 1 }
}



# t_show: ask the test widget for the zle state, put the fields in SHOW_*.
typeset -g SHOW_PD SHOW_BUF SHOW_RH SHOW_HL SHOW_AS SHOW_PO
t_show() {
  t_send $K_SHOW
  t_expect "SHOW PD<" || return 1
  t_expect " END" || return 1
  local s=$BEFORE
  SHOW_PD=${s%%> BUF<*}
  s=${s#*> BUF<}; SHOW_BUF=${s%%> RH<*}
  s=${s#*> RH<};  SHOW_RH=${s%%> HL<*}
  s=${s#*> HL<};  SHOW_HL=${s%%> AS<*}
  s=${s#*> AS<};  SHOW_AS=${s%%> PO<*}
  s=${s#*> PO<};  SHOW_PO=${s%>}
}

# t_pd <marker>: the marker (PREDISPLAY minus its trailing space) is <marker>.
# Checked through the widget because zle redraws only the changed characters.
t_pd() { t_show || return 1; is "$SHOW_PD" "$1 " "PREDISPLAY" }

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

# ---- assertions -----------------------------------------------------------------


typeset -g MARK_MANUAL='✦ claude [manual] ❯'
typeset -g ASK='ask | --stdin | --backend | claude | --mode'

# =================================================================================
# Tests
# =================================================================================

test_toggle_changes_marker() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " || return 1
  contains "$SHOW_RH" "fg=208" || return 1
  contains "$SHOW_RH" "memo=cli-agent" || return 1
  log_has "backends" || return 1
  log_has "modes | claude" || return 1
  # The marker colour must not leak onto typed text (zsh 5.9 extends a P
  # region that ends at the PREDISPLAY/BUFFER boundary).
  t_send zz; t_show || return 1
  is "$SHOW_BUF" zz || return 1
  lacks "$RAW" $'208mz' "typed text drawn in the marker colour" || return 1
  t_send $'\x15'
  t_send $K_TOGGLE
  t_show || return 1
  is "$SHOW_PD" "" "marker after toggle off" || return 1
  lacks "$SHOW_RH" "cli-agent" || return 1
  # second toggle-on reuses the cached backends and modes
  t_send $K_TOGGLE; t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " || return 1
  log_count 'backends'; is "$REPLY" 1 "backends calls" || return 1
  log_count 'modes*'; is "$REPLY" 1 "modes calls" || return 1
}

test_marker_color_override() {
  t_start "CLI_AGENT_COLOR=33" || return 1
  t_send $K_TOGGLE; t_show || return 1
  contains "$SHOW_RH" "fg=33" || return 1
}

test_toggle_key_override() {
  t_start "CLI_AGENT_KEY_TOGGLE='^G'" || return 1
  t_send $'\a'; t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " || return 1
  t_send $'\a'; t_show || return 1
  is "$SHOW_PD" "" || return 1
}

test_ask_in_agent_mode() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line hello
  t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  log_has "$ASK | manual | msg=hello" || return 1
  log_none 'ask*last=*' || return 1
  # The typed line stays on screen above the reply, which starts on its own line
  # and does not staircase (each \n reaches the terminal as \r\n).
  contains "$RAW" $'REPLY:hello\r\nLINE2\r\n' "raw output" || return 1
  _t_clean $RAW
  contains "$REPLY" "$MARK_MANUAL hello"$'\n'"REPLY:hello" || return 1
  # Still in agent mode, line editor still in raw mode (Shift+Tab acts at once).
  t_send $K_STAB
  t_pd "✦ claude [acceptEdits] ❯" || return 1
  t_show || return 1
  is "$SHOW_BUF" "" || return 1
}

test_message_with_shell_metacharacters() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line 'what is "$HOME"; `id` "q" '"'s'"' *'
  t_expect 'REPLY:what is "$HOME"' || return 1
  t_expect "PROMPT> " || return 1
  log_has "$ASK | manual | msg="'what is "$HOME"; `id` "q" '"'s'"' *' || return 1
}

test_multiline_message() {
  t_start || return 1
  t_send $K_TOGGLE
  t_send line1; t_send $K_CTRLJ; t_line line2
  t_expect "LINE2" || return 1
  t_expect "PROMPT> " || return 1
  log_has "$ASK | manual | msg=line1\\nline2" || return 1
}

test_off_runs_shell_command() {
  t_start || return 1
  t_line 'echo h$((0))i'
  t_expect "h0i" || return 1
  t_sync || return 1
  log_none '*' || return 1
}

# The plugin exports its protocol number for `cli-agent doctor`; children of
# the shell (the binary) see it.
test_plugin_exports_protocol_version() {
  t_start || return 1
  t_line 'echo PV=$(printenv CLI_AGENT_PLUGIN_VERSION)'
  t_expect "PV=1" || return 1
}

test_empty_line_does_nothing() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line '   '
  t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " || return 1
  log_none 'ask*' || return 1
  log_none 'reset*' || return 1
}

test_shift_tab_cycles_modes() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  local m
  for m in acceptEdits plan auto manual; do
    t_send $K_STAB
    t_pd "✦ claude [$m] ❯" || return 1
  done
  log_count 'modes*'; is "$REPLY" 1 "modes calls" || return 1
  t_send $K_STAB; t_send $K_STAB   # -> plan
  t_line hi
  t_expect "REPLY:hi" || return 1
  log_has "$ASK | plan | msg=hi" || return 1
}

test_shift_tab_off_keeps_original() {
  t_start '_t_orig() { zle -M ORIG-STAB-$((6*7)) }; zle -N _t_orig; bindkey "^[[Z" _t_orig' || return 1
  t_send $K_STAB
  t_expect "ORIG-STAB-42" || return 1
  # also after a toggle on/off round trip
  t_send $K_TOGGLE; t_send $K_TOGGLE; t_show || return 1
  is "$SHOW_PD" "" || return 1
  t_send $K_STAB
  t_expect "ORIG-STAB-42" || return 1
}

test_shift_tab_off_does_not_call_fake() {
  t_start || return 1
  t_send $K_STAB
  t_sync || return 1
  log_none '*' || return 1
}

test_alt_a_single_backend() {
  t_start '_t_orig() { zle -M ORIG-ALTA-$((6*7)) }; zle -N _t_orig; bindkey "^[a" _t_orig' || return 1
  t_send $K_ALTA
  t_expect "ORIG-ALTA-42" || return 1
  t_send $K_TOGGLE
  t_send $K_ALTA
  t_expect "only claude installed" || return 1
  t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " || return 1
}

test_alt_a_cycles_installed_backends() {
  t_start "" "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\ngemini\tmissing\n' || return 1
  t_send $K_TOGGLE
  t_send $K_STAB   # claude: acceptEdits
  t_send $K_ALTA
  t_pd "✦ codex [suggest] ❯" || return 1
  t_send $K_ALTA
  t_pd "$MARK_MANUAL" || return 1   # switching backend resets to its default mode
  log_none 'modes | gemini' || return 1
}

test_slash_new_resets() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line /new
  t_expect "new conversation" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  log_has "reset | --backend | claude" || return 1
  log_none 'ask*' || return 1
}

test_slash_resume_lists() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  t_line /resume
  t_expect "FAKE-RESUME --backend claude" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  log_has "resume | --backend | claude" || return 1
  log_none 'ask*' || return 1
  log_count 'warm*'; is "$REPLY" 1 "warm calls after a plain /resume" || return 1
}

test_slash_resume_n_rewarms() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  t_line "/resume 2"
  t_expect "FAKE-RESUME --backend claude 2" || return 1
  local deadline=$(( EPOCHREALTIME + 2 ))
  while (( EPOCHREALTIME < deadline )); do log_count 'warm*'; (( REPLY >= 2 )) && break; zselect -t 5; done
  log_calls
  local -a seq=(${(M)reply:#(resume|warm)*})
  is "${(j:;:)seq}" "warm | --backend | claude | --mode | manual;resume | --backend | claude | 2;warm | --backend | claude | --mode | manual" "call order" || return 1
  log_none 'ask*' || return 1
}

test_slash_exit_leaves() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line /exit
  t_show || return 1
  is "$SHOW_PD" "" || return 1
  t_line 'echo h$((0))i'
  t_expect "h0i" || return 1
  log_none 'ask*' || return 1
}

test_slash_agent_and_mode() {
  t_start "" "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\ngemini\tmissing\n' || return 1
  t_send $K_TOGGLE
  t_line '/agent codex'
  t_pd "✦ codex [suggest] ❯" || return 1
  t_line '/agent gemini'
  t_expect "gemini is not installed" || return 1
  t_line '/agent bogus'
  t_expect "unknown backend: bogus" || return 1
  t_show || return 1
  is "$SHOW_PD" "✦ codex [suggest] ❯ " || return 1
  t_line '/mode full-auto'
  t_pd "✦ codex [full-auto] ❯" || return 1
  t_line '/mode plan'
  t_expect "unknown mode for codex: plan" || return 1
  t_line '/mode'
  t_expect "modes: suggest auto-edit full-auto" || return 1
  t_line '/agent'
  t_expect "backends: claude codex" || return 1
  t_line '/agent claude'
  t_pd "$MARK_MANUAL" || return 1
  log_none 'ask*' || return 1
}

test_slash_help() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line /help
  t_expect "Shift+Tab" || return 1
  t_expect "/new" || return 1
  log_none 'ask*' || return 1
}

test_unknown_slash_goes_to_ai() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line '/review this'
  t_expect "REPLY:/review this" || return 1
  log_has "$ASK | manual | msg=/review this" || return 1
}

test_bang_runs_shell_command() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line '!echo x$((1+1))'
  t_expect "x2" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " "still in agent mode" || return 1
  log_none 'ask*' || return 1
}

test_status_preserved() {
  t_start || return 1
  t_line false
  t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE
  t_line hi
  t_expect "REPLY:hi" || return 1
  t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE
  t_line 'echo ST=$?'
  t_expect "ST=1" || return 1
}

test_history_kept_apart() {
  # On macOS CI, zsh under zpty stops reading input after these command
  # sequences (xtrace shows the next line is never accepted; the shell stays
  # alive). Not reproduced on Linux or in a real terminal; skipped there
  # until someone can debug it on a Mac.
  [[ $OSTYPE == darwin* ]] && { print -- "     (macOS zpty hang, skipped)"; return 0 }
  t_start || return 1
  t_line 'echo f$((0))irst'
  t_expect "f0irst" || return 1
  t_send $K_TOGGLE
  t_line zqhello
  t_expect "REPLY:zqhello" || return 1
  t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE
  t_line 'fc -l; echo D$((0))ONE'
  t_expect "D0ONE" || return 1
  contains "$BEFORE" 'echo f$((0))irst' "fc -l output" || return 1
  lacks "$BEFORE" zqhello "fc -l output" || return 1
  local hf=$DIR/state/cli-agent/history
  [[ -f $hf ]] || { REASON="no agent history file $hf"; return 1 }
  is "$(<$hf)" zqhello "history file" || return 1
  is "$(zstat -o +mode $hf)" "0100600" "history file mode" || return 1
  t_line 'exit'
  local deadline=$(( EPOCHREALTIME + TIMEOUT ))
  while [[ ! -s $DIR/zhist ]] && (( EPOCHREALTIME < deadline )); do zselect -t 2; done
  [[ -s $DIR/zhist ]] || { REASON='$HISTFILE was not written on exit'; return 1 }
  contains "$(<$DIR/zhist)" 'fc -l' '$HISTFILE' || return 1
  lacks "$(<$DIR/zhist)" zqhello '$HISTFILE' || return 1
}

test_history_capped_at_1000() {
  t_start || return 1
  mkdir -p $DIR/state/cli-agent
  print -l old{1..1005} > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_line newest
  t_expect "REPLY:newest" || return 1
  t_expect "PROMPT> " || return 1
  local -a lines=("${(@f)$(<$DIR/state/cli-agent/history)}")
  is "$#lines" 1000 "history lines" || return 1
  is "$lines[1]" old7 || return 1
  is "$lines[-1]" newest || return 1
}

test_up_down_recall_agent_history() {
  t_start 'print -s "echo shellhist"' || return 1
  mkdir -p $DIR/state/cli-agent
  print -rl old1 'old2\nsecond line' > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_send draft
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" $'old2\nsecond line' || return 1
  t_send $K_UP; t_show || return 1     # cursor is at the end: moves up a line first
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" old1 || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" old1 "at the oldest entry" || return 1
  t_send $K_DOWN; t_show || return 1
  is "$SHOW_BUF" $'old2\nsecond line' || return 1
  t_send $K_DOWN; t_send $K_DOWN; t_show || return 1
  is "$SHOW_BUF" draft || return 1
  # Off: Up is the shell's own history again.
  t_send $'\x15'   # Ctrl+U clears the line
  t_send $K_TOGGLE
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" "echo shellhist" || return 1
}

test_vi_mode() {
  t_start "" "bindkey -v; KEYTIMEOUT=1" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> " || return 1
  log_has "$ASK | manual | msg=hello" || return 1
  # Enter from the command keymap
  t_send vimsg; t_send $K_ESC; zselect -t 20
  t_send $K_ENTER
  t_expect "REPLY:vimsg" || return 1
  t_expect "PROMPT> " || return 1
  # like a normal accept-line, the next line starts in insert mode
  t_send abc; t_show || return 1
  is "$SHOW_BUF" abc "typed after a turn sent from vicmd" || return 1
  t_send $'\x15'
  # Shift+Tab in insert mode and in command mode
  t_send $K_STAB
  t_pd "✦ claude [acceptEdits] ❯" || return 1
  t_send $K_ESC; zselect -t 20
  t_send $K_STAB
  t_pd "✦ claude [plan] ❯" || return 1
  t_send $K_TOGGLE; t_show || return 1     # toggle from vicmd
  is "$SHOW_PD" "" || return 1
  t_send i; t_line 'echo v$((0))i'
  t_expect "v0i" || return 1
}

test_last_command_passed_once() {
  # On macOS CI, zsh under zpty stops reading input after these command
  # sequences (xtrace shows the next line is never accepted; the shell stays
  # alive). Not reproduced on Linux or in a real terminal; skipped there
  # until someone can debug it on a Mac.
  [[ $OSTYPE == darwin* ]] && { print -- "     (macOS zpty hang, skipped)"; return 0 }
  t_start || return 1
  t_line true
  t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE
  t_line m1
  t_expect "REPLY:m1" || return 1
  t_line m2
  t_expect "REPLY:m2" || return 1
  t_expect "PROMPT> " || return 1
  log_has "$ASK | manual | last=true:0 | msg=m1" || return 1
  log_has "$ASK | manual | msg=m2" || return 1
  t_send $K_TOGGLE
  t_line 'false'
  t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE
  t_line m3
  t_expect "REPLY:m3" || return 1
  log_has "$ASK | manual | last=false:1 | msg=m3" || return 1
  # !cmd counts as a command
  t_line '!true'
  t_expect "PROMPT> " || return 1
  t_line m4
  t_expect "REPLY:m4" || return 1
  log_has "$ASK | manual | last=true:0 | msg=m4" || return 1
}

test_ctrl_c_stops_reply() {
  t_start || return 1
  t_line false
  t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE
  t_line slow
  t_expect "WAITING" || return 1
  t_send $K_CTRLC
  t_expect "INTERRUPTED" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " "still in agent mode" || return 1
  is "$SHOW_BUF" "" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  _t_clean $RAW
  lacks "$REPLY" NOT-INTERRUPTED || return 1
  t_expect "PROMPT> " || return 1
  t_send $K_TOGGLE
  t_line 'echo ST=$?'
  t_expect "ST=1" || return 1
}

test_missing_binary() {
  t_start "" "" "CLI_AGENT_BIN=$TMP/nonexistent/cli-agent" || return 1
  t_send $K_TOGGLE
  t_expect "cli-agent: cannot run" || return 1
  t_show || return 1
  is "$SHOW_PD" "" || return 1
  t_line 'echo h$((0))i'
  t_expect "h0i" || return 1
}

wait_log() { # wait_log <exact entry>: the fake's log gains it within 2 s (async calls)
  local deadline=$(( EPOCHREALTIME + 2 ))
  while (( EPOCHREALTIME < deadline )); do
    log_calls; (( ${reply[(Ie)$1]} )) && return 0
    zselect -t 5
  done
  log_has "$1"
}

test_toggle_prewarms_backend() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  # the prompt is usable immediately: warm runs in the background
  t_line hello
  t_expect "REPLY:hello" || return 1
  # toggling off and on again warms again (refreshes the idle timer)
  t_send $K_TOGGLE; t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  local deadline=$(( EPOCHREALTIME + 2 ))
  while (( EPOCHREALTIME < deadline )); do log_count 'warm*'; (( REPLY >= 2 )) && break; zselect -t 5; done
  log_count 'warm*'; (( REPLY == 2 )) || { REASON="warm calls: $REPLY"; return 1 }
  lacks "$OUT" "fake: unknown command" || return 1
}

test_switch_backend_prewarms() {
  t_start "" "" 'FAKE_BACKENDS=claude\tinstalled\ncodex\tinstalled\n' || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_ALTA
  t_pd "✦ codex [suggest] ❯" || return 1
  wait_log "warm | --backend | codex | --mode | suggest" || return 1
}

test_slash_new_rewarms() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  wait_log "warm | --backend | claude | --mode | manual" || return 1
  t_line /new
  t_expect "new conversation" || return 1
  # reset first, then a fresh warm process for the new conversation
  local deadline=$(( EPOCHREALTIME + 2 ))
  while (( EPOCHREALTIME < deadline )); do log_count 'warm*'; (( REPLY >= 2 )) && break; zselect -t 5; done
  log_calls
  local -a seq=(${(M)reply:#(reset|warm)*})
  is "${(j:;:)seq}" "warm | --backend | claude | --mode | manual;reset | --backend | claude;warm | --backend | claude | --mode | manual" "call order" || return 1
}

test_no_warm_opt_out() {
  t_start "" "" CLI_AGENT_NO_WARM=1 || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello; t_expect "REPLY:hello" || return 1
  log_count 'warm*'; is "$REPLY" 0 "warm calls with CLI_AGENT_NO_WARM=1" || return 1
}

test_no_spawn_at_source() {
  t_start || return 1
  t_sync || return 1
  log_none '*' || return 1
  # Sourcing in a plain shell without cli-agent anywhere works, silently.
  local out
  out=$(cd $TMP && env -i HOME=$TMP PATH=/usr/bin:/bin zsh -f -c "source ${(q)PLUGIN} && print sourced-ok" 2>&1)
  is "$out" sourced-ok "plain zsh -f -c source" || return 1
  # Interactively, no fork/exec happens while the plugin is sourced.
  if (( $+commands[strace] )); then
    local d=$TMP/strace; mkdir -p $d
    print -r -- ": > $d/before; source ${(q)PLUGIN}; : > $d/after; exit" > $d/.zshrc
    ZDOTDIR=$d HOME=$d TERM=xterm-256color zpty S strace -f -o $d/trace -e trace=execve,fork,vfork,clone,clone3,openat zsh -d -i
    local deadline=$(( EPOCHREALTIME + 5 ))
    while [[ ! -f $d/after ]] && (( EPOCHREALTIME < deadline )); do zselect -t 2; done
    zselect -t 20; zpty -d S 2>/dev/null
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

test_binary_resolution() {
  local out
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin zsh -f -c "source ${(q)PLUGIN}; CLI_AGENT_BIN=/x/y _cli_agent_bin; print -r -- \$REPLY")
  is "$out" /x/y "CLI_AGENT_BIN" || return 1
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin zsh -f -c "source ${(q)PLUGIN}; _cli_agent_bin; print -r -- \$REPLY")
  if [[ -x $ROOT/bin/cli-agent ]]; then is "$out" $ROOT/bin/cli-agent "dev binary" || return 1
  else is "$out" cli-agent "PATH lookup" || return 1; fi
}

test_real_plugin_stack() {
  local omz=$REAL_HOME/.oh-my-zsh/custom/plugins
  if [[ ! -r $omz/zsh-autosuggestions/zsh-autosuggestions.zsh || ! -r $omz/zsh-syntax-highlighting/zsh-syntax-highlighting.zsh ]]; then
    print -- "     (zsh-autosuggestions/zsh-syntax-highlighting not installed, skipped)"
    return 0
  fi
  t_start "source ${(q)omz}/zsh-autosuggestions/zsh-autosuggestions.zsh" \
    "source ${(q)omz}/zsh-syntax-highlighting/zsh-syntax-highlighting.zsh; bindkey -v; KEYTIMEOUT=1" || return 1
  t_line 'echo h$((0))i'
  t_expect "h0i" || return 1
  t_expect "PROMPT> " || return 1
  t_show || return 1
  is "$SHOW_HL" main "highlighters before" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_HL" "" "highlighters muted" || return 1
  is "$SHOW_AS" 1 "autosuggestions disabled" || return 1
  contains "$SHOW_RH" "memo=cli-agent" || return 1
  t_send hello; t_show || return 1
  contains "$SHOW_RH" "memo=cli-agent" "marker highlight survives z-sy-h redraw" || return 1
  t_send $K_ENTER
  t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> " || return 1
  log_has "$ASK | manual | last=echo h\$((0))i:0 | msg=hello" || return 1
  t_send $K_STAB
  t_pd "✦ claude [acceptEdits] ❯" || return 1
  t_send $K_TOGGLE; t_show || return 1
  is "$SHOW_PD" "" || return 1
  is "$SHOW_HL" main "highlighters restored" || return 1
  is "$SHOW_AS" 0 "autosuggestions re-enabled" || return 1
  t_line 'echo b$((0))ye'
  t_expect "b0ye" || return 1
  log_none 'ask*bye*' || return 1
}

# ---- review findings ------------------------------------------------------------

typeset -g K_CTRLZ=$'\x1a' K_CTRLO=$'\x0f' K_ALTSHIFTA=$'\eA' K_ALTENTER=$'\e\r'

# t_cmd <command>: in agent mode, run <command> through !cmd and set CMDOUT to
# its output.
integer -g NCMD=0
t_cmd() {
  (( NCMD++ ))
  t_line "!$1; print CMD\$(( $NCMD * 1000 ))END"
  t_expect "CMD$(( NCMD * 1000 ))END" || return 1
  CMDOUT=$BEFORE
}

# Ctrl+Z during a reply must not run the typed line as a command (spec §4).
test_ctrl_z_during_reply() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line slow
  t_expect "WAITING" || return 1
  t_send $K_CTRLZ
  zselect -t 50
  t_send $K_CTRLC
  t_expect "INTERRUPTED" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_pd "$MARK_MANUAL" || return 1
  t_cmd 'jobs; print JOBS=$#jobstates' || return 1
  contains "$CMDOUT" "JOBS=0" "no stopped job" || return 1
  _t_clean $RAW
  lacks "$REPLY" "command not found" || return 1
  log_count 'ask*'; is "$REPLY" 1 "ask calls" || return 1
}

# Even when the binary does get stopped (an old core), the line is not run.
test_ctrl_z_stopped_binary_runs_nothing() {
  t_start || return 1
  t_send $K_TOGGLE
  t_line slowstop
  t_expect "WAITING" || return 1
  t_send $K_CTRLZ
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_pd "$MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_BUF" "" || return 1
  t_cmd 'print ALIVE' || return 1
  _t_clean $RAW
  lacks "$REPLY" "command not found" || return 1
  log_count 'ask*'; is "$REPLY" 1 "ask calls" || return 1
}

# accept-and-hold (Alt+Shift+A), accept-line-and-down-history (Ctrl+O) and
# accept-and-infer-next-history go to the agent when on, run the line when off.
test_other_accept_widgets() {
  t_start "" "bindkey -e; bindkey '^Xi' accept-and-infer-next-history" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  local k n=0
  for k in $K_CTRLO $K_ALTSHIFTA $'\x18i'; do
    (( n++ ))
    t_send "echo PW\$((1+$n))NED$k"
    t_expect "REPLY:echo PW\$((1+$n))NED" || return 1
    t_expect "PROMPT> $MARK_MANUAL" || return 1
    log_has "$ASK | manual | msg=echo PW\$((1+$n))NED" || return 1
  done
  t_show || return 1
  is "$SHOW_BUF" "" "line after a widget-sent turn" || return 1
  _t_clean $RAW
  lacks "$REPLY" PW2NED || return 1
  lacks "$REPLY" PW3NED || return 1
  lacks "$REPLY" PW4NED || return 1
  # off: the original widgets
  t_send $K_TOGGLE; t_show || return 1
  is "$SHOW_PD" "" || return 1
  t_send "echo OF\$((1+1))F$K_ALTSHIFTA"
  t_expect "OF2F" || return 1
  t_show || return 1
  is "$SHOW_BUF" 'echo OF$((1+1))F' "accept-and-hold keeps the line" || return 1
  log_none 'ask*OF*' || return 1
}

# Another plugin redefining zle-line-init after this one (oh-my-zsh vi-mode
# does) must not lose the marker or the history reset on a new line.
_t_line_init_clobbered() { # rc-after-source
  local newest='!print X$((1+1))X'
  t_start "" "$1" || return 1
  mkdir -p $DIR/state/cli-agent
  print -l a1 a2 a3 > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line '!print X$((1+1))X'
  t_expect "X2X" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_pd "$MARK_MANUAL" || return 1
  t_send typed; t_show || return 1
  t_send $K_CTRLC
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_pd "$MARK_MANUAL" || return 1
  # (synchronise before Ctrl+C: the tty discards unread input on SIGINT)
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" "$newest" || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" a3 || return 1
  t_send $K_CTRLC
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" "$newest" "Up,Up,Ctrl+C,Up recalls the newest entry" || return 1
}
test_line_init_clobbered_after_source() {
  _t_line_init_clobbered '_t_other_line_init() { : }; zle -N zle-line-init _t_other_line_init'
}
test_line_init_clobbered_by_omz_vi_mode() {
  local vm=$REAL_HOME/.oh-my-zsh/plugins/vi-mode/vi-mode.plugin.zsh
  if [[ ! -r $vm ]]; then print -- "     (oh-my-zsh vi-mode not installed, skipped)"; return 0; fi
  _t_line_init_clobbered "source ${(q)vm}; KEYTIMEOUT=1; RPS1="
}
# Clobbered again at every prompt, after this plugin's precmd: the history
# index is still reset and the marker comes back with the first redraw.
test_line_init_clobbered_every_prompt() {
  t_start "" '_t_other_line_init() { : }; _t_clobber() { zle -N zle-line-init _t_other_line_init }; precmd_functions+=(_t_clobber)' || return 1
  mkdir -p $DIR/state/cli-agent
  print -l a1 a2 a3 > $DIR/state/cli-agent/history
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  # (synchronise before Ctrl+C: the tty discards unread input on SIGINT)
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" a3 || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" a2 || return 1
  t_send $K_CTRLC
  t_expect "PROMPT> " || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" a3 "Up,Up,Ctrl+C,Up recalls the newest entry" || return 1
  t_send $'\x15'
  t_line '!print Y$((1+1))Y'
  t_expect "Y2Y" || return 1
  t_send q; zselect -t 20; t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " "marker after the first redraw" || return 1
}

# Re-sourcing the plugin (source ~/.zshrc) while on keeps the state.
test_resource_while_on() {
  t_start '_t_orig() { zle -M ORIG-STAB-$((6*7)) }; zle -N _t_orig; bindkey "^[[Z" _t_orig' \
    '_t_wrap() { zle _t_orig_al -- "$@" }; zle -A accept-line _t_orig_al; zle -N accept-line _t_wrap' || return 1
  t_send $K_TOGGLE
  t_send $K_STAB
  t_pd "✦ claude [acceptEdits] ❯" || return 1
  t_line "!source ${(q)PLUGIN}"
  t_expect "PROMPT> ✦ claude [acceptEdits] ❯" || return 1
  t_pd "✦ claude [acceptEdits] ❯" || return 1
  t_send $K_STAB
  t_pd "✦ claude [plan] ❯" || return 1
  t_line hi
  t_expect "REPLY:hi" || return 1
  log_has "$ASK | plan | last=source $PLUGIN:0 | msg=hi" || return 1
  local round
  for round in 1 2; do
    t_send $K_TOGGLE; t_show || return 1
    is "$SHOW_PD" "" "off (round $round)" || return 1
    t_send $K_STAB
    t_expect "ORIG-STAB-42" || return 1
    t_send $K_UP; t_show || return 1
    local want="source "; (( round == 2 )) && want='echo o$((0))k'
    contains "$SHOW_BUF" "$want" "Up is shell history (round $round)" || return 1
    t_send $'\x15'
    t_line 'echo o$((0))k'
    t_expect "o0k" || return 1
    t_send $K_TOGGLE; t_show || return 1
    is "$SHOW_PD" "✦ claude [plan] ❯ " "on (round $round)" || return 1
  done
  log_count 'backends'; is "$REPLY" 1 "backends calls" || return 1
}

# Alt+Enter inserts a newline while on (emacs and vi insert), not when off.
test_alt_enter_newline() {
  local km
  for km in -e -v; do
    t_start "" "bindkey $km; KEYTIMEOUT=1" || return 1
    t_send $K_TOGGLE
    t_expect "$MARK_MANUAL" || return 1
    t_send a; t_send $K_ALTENTER; t_send b; t_show || return 1
    is "$SHOW_BUF" $'a\nb' "Alt+Enter ($km)" || return 1
    log_none 'ask*' || return 1
    t_send $'\x15'; t_send $'\x15'
    t_send $K_TOGGLE
    t_line "bindkey -M emacs '^[^M'; bindkey -M viins '^[^M'; print BK\$((1))"
    t_expect "BK1" || return 1
    lacks "$BEFORE" cli-agent "bindings off ($km)" || return 1
  done
}

# ask failing (exit 2: usage, 3: backend error) shows its stderr; mode stays on.
test_ask_failure_shown() {
  t_start || return 1
  t_send $K_TOGGLE
  local n
  for n in 2 3; do
    t_line fail$n
    t_expect "cli-agent: failure $n on stderr" || return 1
    t_expect "PROMPT> $MARK_MANUAL" || return 1
    t_pd "$MARK_MANUAL" || return 1
  done
  t_line hello
  t_expect "REPLY:hello" || return 1
}

# Ctrl+C on an edited line: a fresh line, still in agent mode, marker shown.
test_ctrl_c_on_edited_line() {
  t_start || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_send 'half typed'; t_show || return 1
  is "$SHOW_BUF" 'half typed' || return 1
  t_send $K_CTRLC
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " || return 1
  is "$SHOW_BUF" "" || return 1
  log_none 'ask*' || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
}

# Parsing and setup do not depend on the user's options.
test_user_options() {
  local out
  out=$(env -i HOME=$TMP PATH=/usr/bin:/bin zsh -f -c "setopt sh_glob ksh_glob ksh_arrays no_extended_glob; source ${(q)PLUGIN} && print -r -- memo=\$_cli_agent_memo" 2>&1)
  is "$out" "memo=1" "source under sh_glob ksh_glob ksh_arrays" || return 1
  # (not sh_glob here: zsh's own add-zle-hook-widget dispatcher breaks under it)
  t_start "setopt ksh_glob ksh_arrays sh_word_split no_extended_glob" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line 'hello there'
  t_expect "REPLY:hello there" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_send $K_STAB
  t_pd "✦ claude [acceptEdits] ❯" || return 1
  t_send $K_UP; t_show || return 1
  is "$SHOW_BUF" 'hello there' || return 1
}


# Terminals with semantic-prompt integration (Ghostty, kitty, ...) erase the
# "prompt" on resize. A reply runs inside zle, without preexec, so the plugin
# must mark it as command output itself (OSC 133;C ... 133;D;<status>), else a
# window resize or tab switch wipes the reply.
typeset -g OSC_C=$'\e]133;C\a'
test_semantic_marks_around_reply() {
  t_start '_ghostty_state=0' || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello; t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> " || return 1
  local before=${RAW%%REPLY:hello*} after=${RAW#*REPLY:hello}
  contains "$before" "$OSC_C" "133;C before the reply" || return 1
  contains "$after" $'\e]133;D;0\a' "133;D;0 after the reply" || return 1
  t_line fail2; t_expect "failure 2" || return 1; t_expect "PROMPT> " || return 1
  contains "$RAW" $'\e]133;D;2\a' "133;D carries the exit status" || return 1
}

test_no_semantic_marks_without_integration() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello; t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> " || return 1
  lacks "$RAW" $'\e]133;' "OSC 133 without a terminal integration" || return 1
}

# ---- key conflicts (spec 5.1) ---------------------------------------------------

# The plugin exports its effective keys for `cli-agent doctor` and the daemon's scan.
test_exports_effective_keys() {
  t_start || return 1
  t_line 'echo KEYS=$(printenv CLI_AGENT_KEYS)E'
  t_expect 'KEYS=toggle=^@ mode=^[[Z backend=^[a newline=^[^ME' || return 1
}

test_exports_overridden_keys() {
  t_start "CLI_AGENT_KEY_TOGGLE='^G' CLI_AGENT_KEY_MODE='^[m' CLI_AGENT_KEY_BACKEND='^[b'" || return 1
  t_line 'echo KEYS=$(printenv CLI_AGENT_KEYS)E'
  t_expect 'KEYS=toggle=^G mode=^[m backend=^[b newline=^[^ME' || return 1
}

# Prepares a cached signature (the daemon writes keymap.sig) before the plugin loads.
typeset -g SIG_ARG='mkdir -p $XDG_STATE_HOME/cli-agent; print -r -- abc123def456 > $XDG_STATE_HOME/cli-agent/keymap.sig'
typeset -g KEYNOTE='cli-agent doctor'

test_key_conflict_notice_once_per_signature() {
  t_start $SIG_ARG || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_expect "$KEYNOTE" || { REASON="no notice on first toggle-on: $REASON"; return 1 }
  local warned=$DIR/state/cli-agent/keymap.warned
  [[ $(<$warned) == abc123def456 ]] || { REASON="warned file: $(<$warned)"; return 1 }
  # the same signature never warns again, on or off
  t_send $K_TOGGLE; t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_SHOW; t_expect "SHOW PD<" || return 1
  lacks "$BEFORE" "$KEYNOTE" "second toggle-on, same signature" || return 1
  # a new signature warns once more
  print -r -- 0123456789ab > $DIR/state/cli-agent/keymap.sig
  t_send $K_TOGGLE; t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_expect "$KEYNOTE" || { REASON="no notice for a new signature: $REASON"; return 1 }
  [[ $(<$warned) == 0123456789ab ]] || { REASON="warned file: $(<$warned)"; return 1 }
}

test_key_conflict_silent_when_none_or_missing() {
  t_start 'mkdir -p $XDG_STATE_HOME/cli-agent; print -r -- none > $XDG_STATE_HOME/cli-agent/keymap.sig' || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_SHOW; t_expect "SHOW PD<" || return 1
  lacks "$BEFORE" "$KEYNOTE" "signature none" || return 1
  # "none" is recorded, so a conflict that comes back warns again
  [[ $(<$DIR/state/cli-agent/keymap.warned) == none ]] || { REASON="none not recorded"; return 1 }
  zpty -d Z 2>/dev/null
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_send $K_SHOW; t_expect "SHOW PD<" || return 1
  lacks "$BEFORE" "$KEYNOTE" "no cache at all" || return 1
  [[ ! -e $DIR/state/cli-agent/keymap.warned ]] || { REASON="warned written without a cache"; return 1 }
}

# ---- background turns (spec §4.1, §7, §8; ADR 0006) --------------------------------

# The fake turn's folder, its out file and a release (the fake waits for it).
t_turn_dir() { local -a d=($DIR/state/turns/*(N/)); REPLY=${d[1]-} }
t_release() { : > $DIR/state/release$1 }
# t_wait_out <text>: wait until the fake turn's out file holds <text>.
t_wait_out() {
  local deadline=$(( EPOCHREALTIME + TIMEOUT )) REPLY
  while (( EPOCHREALTIME < deadline )); do
    t_turn_dir
    [[ -n $REPLY && -r $REPLY/out && "$(<$REPLY/out)" == *"$1"* ]] && return 0
    zselect -t 5
  done
  REASON="the turn never wrote ${(qqqq)1}"; return 1
}
# Alive unless a read hits the end of the pty: `zpty -rt` returns 0 with data,
# 1 without, 2 once the shell is gone and the output drained (`zpty -t` blocks
# on a live shell). Output read on the way is kept in OUT and RAW.
t_alive() {
  local c; integer rc
  while :; do
    zpty -rt $PTY c 2>/dev/null; rc=$?
    (( rc == 0 )) || break
    RAW+=$c; OUT+=$c
  done
  (( rc != 2 ))
}
t_wait_dead() {
  local deadline=$(( EPOCHREALTIME + TIMEOUT ))
  while (( EPOCHREALTIME < deadline )); do t_alive || return 0; zselect -t 5; done
  REASON="the shell did not exit"; return 1
}
# t_bg: agent mode, start a streaming reply, then Ctrl+Space to the background.
t_bg() { # [message]
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line ${1:-stream}; t_expect PART1 || return 1
  t_send $K_TOGGLE
  t_expect "PROMPT> " || return 1
  t_show || return 1
  is "$SHOW_PD" "" "agent mode off after the detach" || return 1
}

# Spec §4.1 watching -> background: a shell prompt, shell commands run, and
# the agent keeps going.
test_bg_ctrl_space_gives_shell_prompt() {
  t_start || return 1
  t_bg || return 1
  t_line 'print BG$((1+1))OK'
  t_expect BG2OK || return 1
  t_show || return 1
  is "$SHOW_PD" "" "shell prompt, no agent marker" || return 1
  t_line 'print RC=$?'; t_expect RC=0 || return 1   # §7.15: $? stays 0
  log_count 'ask*'; is "$REPLY" 1 "ask calls" || return 1
  t_turn_dir; [[ -n $REPLY ]] || { REASON="no turn folder"; return 1 }
  t_release
  t_wait_out DONE || return 1
  # §7.15: the next question's "last command" is the user's, not the turn
  t_send $K_TOGGLE
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_line again; t_expect "REPLY:again" || return 1
  log_has "$ASK | manual | last=print RC=\$?:0 | msg=again" || return 1
}

# Ctrl+Space again: what was missed, then the rest, then agent mode.
test_bg_resume_shows_missed_then_rest() {
  t_start || return 1
  t_bg stream2 || return 1
  t_release
  t_wait_out PART2 || return 1
  t_send $K_TOGGLE
  t_expect PART2 || return 1
  lacks "$BEFORE" PART1 "already seen output is not repeated" || return 1
  t_release 2
  t_expect PART3 || return 1
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_pd "$MARK_MANUAL" || return 1
  t_turn_dir; [[ -z $REPLY ]] || { REASON="turn folder not deleted"; return 1 }
}

# Ready: the reply ended while in the background.
test_bg_ready_prints_then_agent_mode() {
  t_start || return 1
  t_bg || return 1
  t_release
  t_wait_out DONE || return 1
  t_line 'print AT$((1+1))PROMPT'; t_expect AT2PROMPT || return 1
  t_show || return 1
  is "$SHOW_PD" "" "still a shell prompt while ready" || return 1
  t_send $K_TOGGLE
  t_expect PART2 || return 1
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_pd "$MARK_MANUAL" || return 1
  t_turn_dir; [[ -z $REPLY ]] || { REASON="turn folder not deleted"; return 1 }
  # a new question works again
  t_line again; t_expect "REPLY:again" || return 1
}

# Half-typed input survives watching, a detach and a replay.
test_bg_half_typed_input_kept() {
  t_start || return 1
  t_bg || return 1
  t_send 'echo half'
  t_send $K_TOGGLE                 # watching again
  zselect -t 20
  t_send $K_TOGGLE                 # and back to the background
  t_expect "PROMPT> " || return 1
  t_show || return 1
  is "$SHOW_BUF" 'echo half' "buffer after watch + detach" || return 1
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_BUF" 'echo half' "buffer after the replay" || return 1
  is "$SHOW_PD" "$MARK_MANUAL " "agent mode" || return 1
}

# §7.15: OSC 133 around what is printed.
test_bg_osc133_marks() {
  t_start '_ghostty_state=1' || return 1
  t_bg || return 1
  contains "$RAW" $'\e]133;C\a' || return 1
  contains "$RAW" $'\e]133;D;0\a' "the detach closes the block with 0" || return 1
  RAW=""
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect DONE || return 1
  t_expect "PROMPT> " || return 1
  contains "$RAW" $'\e]133;C\a' "replay block" || return 1
  contains "$RAW" $'\e]133;D;0\a' "replay block ends with the turn's status" || return 1
}

# §8: exit warns once, the second one exits and stops the turn.
test_bg_exit_warns_once() {
  t_start || return 1
  t_bg || return 1
  t_line exit
  t_expect "agent turn running; exit again to stop it" || return 1
  t_alive || { REASON="exited on the first exit"; return 1 }
  t_line exit
  t_wait_dead || return 1
  local deadline=$(( EPOCHREALTIME + TIMEOUT ))
  while (( EPOCHREALTIME < deadline )) && ! log_has ask-stopped 2>/dev/null; do zselect -t 5; done
  log_has ask-stopped || return 1
  # the turn stops by itself and deletes what nobody can read now; what is
  # left of the folder (status.json) is pruned by the next turn
  t_turn_dir; local d=$REPLY
  [[ -z $d || ( ! -e $d/out && ! -e $d/seen ) ]] || { REASON="output left behind in $d"; return 1 }
}

# An ended turn (ready) is not "running": exit leaves at once, folder deleted.
test_bg_exit_when_ready_exits() {
  t_start || return 1
  t_bg || return 1
  t_release
  t_wait_out DONE || return 1
  t_line 'print AT$((1+1))PROMPT'; t_expect AT2PROMPT || return 1
  t_line exit
  t_wait_dead || return 1
  t_turn_dir; [[ -z $REPLY ]] || { REASON="turn folder left behind"; return 1 }
}

test_bg_ctrl_d_warns_once() {
  t_start || return 1
  t_bg || return 1
  t_send $'\x04'
  t_expect "agent turn running; exit again to stop it" || return 1
  t_alive || { REASON="exited on the first Ctrl+D"; return 1 }
  t_send $'\x04'
  t_wait_dead || return 1
}

# No warning without a running turn.
test_exit_without_turn_exits() {
  t_start || return 1
  t_line exit
  t_wait_dead || return 1
}

# Watching: Ctrl+C stops the turn (as today).
test_bg_ctrl_c_while_watching() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line stream; t_expect PART1 || return 1
  t_send $K_CTRLC
  t_expect INTERRUPTED || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_pd "$MARK_MANUAL" || return 1
  t_turn_dir; [[ -z $REPLY ]] || { REASON="turn folder not deleted"; return 1 }
}

# Typed-ahead keys while watching are discarded, not run later.
test_bg_keys_discarded_while_watching() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line stream; t_expect PART1 || return 1
  t_send "echo TYPED$K_ENTER"
  zselect -t 20
  t_release
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  _t_clean $RAW
  lacks "$REPLY" "command not found" || return 1
  t_show || return 1
  is "$SHOW_BUF" "" || return 1
}

# `exec zsh` in the same tab: the turn is found again.
test_bg_exec_zsh_picks_up_turn() {
  t_start || return 1
  t_bg || return 1
  t_line "exec zsh -d -i"
  t_expect "PROMPT> " || return 1
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect PART2 || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  log_count 'turn-dir*'; is "$REPLY" 1 "turn-dir calls" || return 1
}

# Spec §5: sourcing the plugin runs nothing (also startup.zsh).
test_bg_no_process_at_source() {
  t_start || return 1
  [[ ! -s $FAKE_LOG ]] || { REASON="the binary ran at source time: $(<$FAKE_LOG)"; return 1 }
}

# A binary without `attach` (Windows, old): the foreground path, unchanged.
test_bg_foreground_when_no_attach() {
  t_start "" "" FAKE_NO_TURN=1 || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  [[ ! -e $FAKE_LOG.flags ]] || { REASON="ask got turn flags: $(<$FAKE_LOG.flags)"; return 1 }
  t_line again
  t_expect "REPLY:again" || return 1
  log_count 'turn-dir*'; is "$REPLY" 1 "turn-dir probed once" || return 1
}

# The ask gets the turn flags.
test_bg_ask_flags() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello; t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  local f=$(<$FAKE_LOG.flags)
  contains "$f" "--turn-dir $DIR/state/turns/" || return 1
  contains "$f" "--width " || return 1
  contains "$f" "--color on" || return 1
  contains "$f" "--parent " || return 1
  contains "$f" "--tty /dev/" || return 1
  log_has "$ASK | manual | msg=hello" || return 1
}


# ---- the status line (spec §4.2, §7.16; T5) -------------------------------------

typeset -g DOT=' · '
# t_step <text>: what the fake turn is "doing" (its feed prints it).
t_step() { print -rn -- $1 > $DIR/state/step }
# t_feeds: the number of status-feed processes of this test's shell.
# pgrep differs between Linux and macOS (no -c there, and -a means ancestors),
# so count and list with options both have.
t_feeds() { local -a p=($(pgrep -f "status-feed --turn-dir $DIR/" 2>/dev/null)); REPLY=$#p }
t_wait_feeds() { # <count>: wait until that many feeds run
  local deadline=$(( EPOCHREALTIME + TIMEOUT ))
  while (( EPOCHREALTIME < deadline )); do
    t_feeds; (( REPLY == $1 )) && return 0; zselect -t 5
  done
  REASON="$REPLY status-feed process(es), want $1"; return 1
}

# zle redraws only the cells that changed, so a line that is already on
# screen is not sent again: t_po waits (through the zle state) until
# POSTDISPLAY holds <text>, t_drawn until <text> has been sent to the terminal.
t_po() {
  local deadline=$(( EPOCHREALTIME + TIMEOUT ))
  while (( EPOCHREALTIME < deadline )); do
    t_show || return 1
    [[ $SHOW_PO == *"$1"* ]] && return 0
    zselect -t 5
  done
  REASON="POSTDISPLAY never held ${(qqqq)1}; last: ${(qqqq)SHOW_PO}"; return 1
}
t_drawn() {
  local deadline=$(( EPOCHREALTIME + TIMEOUT )) chunk
  while (( EPOCHREALTIME < deadline )); do
    while zpty -rt $PTY chunk 2>/dev/null; do RAW+=$chunk; OUT+=$chunk; done
    _t_clean $RAW
    [[ $REPLY == *"$1"* ]] && return 0
    zselect -t 5
  done
  REASON="never drew ${(qqqq)1}"; return 1
}

test_status_line_appears_and_updates() {
  t_start || return 1
  t_bg || return 1
  t_step "thinking"
  t_po "agent${DOT}0:" || return 1
  t_drawn "agent" || return 1
  t_step "Bash: npm test"
  t_po "Bash: npm test" || return 1
  t_drawn "Bash:" || return 1
  contains "$SHOW_PO" $'\n' "drawn on its own row" || return 1
  contains "$SHOW_PO" "agent${DOT}" || return 1
  contains "$SHOW_PO" "${DOT}Bash: npm test" || return 1
  [[ $SHOW_PO == $'\n'[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]* ]] || { REASON="no spinner in ${(qqqq)SHOW_PO}"; return 1 }
  contains "$SHOW_RH" "fg=8" "dim highlight" || return 1
  is "$SHOW_BUF" "" "the buffer is untouched" || return 1
  # the shell still works under it
  t_line 'print AT$((1+1))PROMPT'; t_expect AT2PROMPT || return 1
}

test_status_line_spinner_advances() {
  t_start || return 1
  t_bg || return 1
  t_step "same step all along"
  t_po "same step all along" || return 1
  local -A seen
  integer i
  # the line is redrawn when its text changes (m:ss: once a second), and
  # the spinner advances with it
  for (( i = 0; i < 40; i++ )); do
    t_show || return 1
    local f=${${SHOW_PO#$'\n'}[1]}
    seen[$f]=1
    zselect -t 10
  done
  (( $#seen >= 3 )) || { REASON="spinner frames seen: ${(k)seen}"; return 1 }
}

test_status_line_waiting_text() {
  t_start || return 1
  t_bg || return 1
  t_step "waiting for another tab"
  t_po "agent${DOT}waiting for another tab" || return 1
  t_drawn "waiting for another tab" || return 1
  lacks "$SHOW_PO" "agent${DOT}0:" "no elapsed time while waiting" || return 1
}

test_status_line_ready_while_idle() {
  t_start || return 1
  t_bg || return 1
  t_po "agent${DOT}" || return 1
  t_release
  # nobody presses a key: the feed's ended line makes it ready and redraws
  t_po "✓ reply ready · Ctrl+Space" || return 1
  t_drawn "✓" || return 1
  lacks "$SHOW_PO" "agent${DOT}" || return 1
  # ready for real: Ctrl+Space prints the unseen output
  t_send $K_TOGGLE
  t_expect PART2 || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_PO" "" "the line is gone after the replay" || return 1
  t_wait_feeds 0 || return 1
}

test_status_line_stopped_on_error() {
  t_start || return 1
  t_bg streamfail || return 1
  t_po "agent${DOT}" || return 1
  t_release
  t_po "✗ agent stopped · Ctrl+Space" || return 1
  t_drawn "✗" || return 1
  t_send $K_TOGGLE
  t_expect PART2 || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_show || return 1
  is "$SHOW_PO" "" || return 1
}

test_status_line_ready_survives_next_prompt() {
  t_start || return 1
  t_bg || return 1
  t_release
  t_po "✓ reply ready · Ctrl+Space" || return 1
  t_line 'print AT$((1+1))PROMPT'; t_expect AT2PROMPT || return 1
  t_expect "PROMPT> " || return 1
  t_show || return 1
  contains "$SHOW_PO" "✓ reply ready · Ctrl+Space" "still there at the next prompt" || return 1
}

test_status_line_shows_the_toggle_key_in_use() {
  t_start "" "" CLI_AGENT_KEY_TOGGLE='^T' || return 1
  t_send $'\x14'; t_expect "$MARK_MANUAL" || return 1
  t_line stream; t_expect PART1 || return 1
  t_send $'\x14'; t_expect "PROMPT> " || return 1
  t_release
  t_po "✓ reply ready · Ctrl+T" || return 1
  t_drawn "✓" || return 1
}

test_key_label() {
  t_start || return 1
  t_line 'for k in "^@" "^T" "^[x" "\C-o" "" "^[[5~" "\M-b"; do _cli_agent_key_label $k; print -rn -- "[$REPLY]"; done; print END'
  t_expect "[Ctrl+Space][Ctrl+T][Alt+x][Ctrl+O][Ctrl+Space][^[[5~][Alt+b]END" || return 1
}

test_status_line_multiline_buffer() {
  t_start || return 1
  t_bg || return 1
  t_send 'echo one'; t_send $'\x16\n'; t_send 'echo two'
  t_step "step after typing"
  t_po "step after typing" || return 1
  is "$SHOW_BUF" $'echo one\necho two' "multi-line buffer" || return 1
  [[ $SHOW_PO == $'\n'*"${DOT}step after typing" ]] || { REASON="POSTDISPLAY ${(qqqq)SHOW_PO}"; return 1 }
  # the line runs as typed, and no status text leaks into it
  t_send $K_ENTER
  t_expect "one" || return 1
  t_sync
}

test_status_line_with_rprompt_and_vi_mode() {
  t_start "RPROMPT=RRRR" "bindkey -v; KEYTIMEOUT=1" || return 1
  t_send $K_TOGGLE
  t_expect "$MARK_MANUAL" || return 1
  t_line stream; t_expect PART1 || return 1
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  t_step "vi step"
  t_po "vi step" || return 1
  t_send $K_ESC; zselect -t 15   # vicmd
  t_step "vicmd step"
  t_po "vicmd step" || return 1
}

# Spec §7.16: another plugin's autosuggestion (POSTDISPLAY) stays, ours comes after.
typeset -g SUGG_RC='
_t_self_insert() { zle .self-insert; POSTDISPLAY="-SUGG" }
zle -N self-insert _t_self_insert
_zsh_autosuggest_accept() { BUFFER+=$POSTDISPLAY; CURSOR=$#BUFFER; POSTDISPLAY="" }
zle -N t-accept _zsh_autosuggest_accept
bindkey -M emacs "^F" t-accept'
test_status_line_keeps_other_postdisplay() {
  t_start "" "$SUGG_RC" || return 1
  t_bg || return 1
  t_send x
  t_step "with suggestion"
  t_po "with suggestion" || return 1
  [[ $SHOW_PO == "-SUGG"$'\n'*"${DOT}with suggestion" ]] || { REASON="POSTDISPLAY ${(qqqq)SHOW_PO}"; return 1 }
  # accepting the suggestion must not take our line into the buffer
  t_send $'\x06'
  t_show || return 1
  is "$SHOW_BUF" "x-SUGG" "buffer after accepting" || return 1
  contains "$SHOW_PO" "agent${DOT}" "our line is back" || return 1
}

test_status_line_keeps_marker_and_highlighting() {
  t_start "" '
_t_hl() { region_highlight+=("0 2 fg=green memo=t-syntax") }
add-zle-hook-widget line-pre-redraw _t_hl
_t_on() { _cli_agent_on=1; _cli_agent_marker }
zle -N _t_on; bindkey -M emacs "^Xm" _t_on' || return 1
  t_bg || return 1
  t_send 'echo hi'
  t_step "coexist"
  t_po "coexist" || return 1
  t_send $'\x18m'
  t_show || return 1
  contains "$SHOW_RH" "fg=green memo=t-syntax" "the other highlighter's region" || return 1
  contains "$SHOW_RH" "fg=8" "our dim region" || return 1
  contains "$SHOW_RH" "memo=cli-agent" "the marker's region" || return 1
  contains "$SHOW_PD" "✦ claude" "the marker" || return 1
  contains "$SHOW_PO" "coexist" || return 1
}

typeset -g SPIN='[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]'
test_status_line_other_message_survives_unchanged_text() {
  t_start "" '_t_msg() { zle -M "OTHERMSG" }; zle -N _t_msg; bindkey -M emacs "^Xn" _t_msg' || return 1
  t_bg || return 1
  # a constant text (waiting: no elapsed time): the feed has nothing to redraw
  t_step "waiting for another tab"; t_po "waiting for another tab" || return 1
  t_send $'\x18n'; t_expect OTHERMSG || return 1
  RAW=""
  zselect -t 40   # many feed lines go by
  t_alive
  [[ $RAW != *$~SPIN* && $RAW != *$'\e[J'* ]] || { REASON="the feed redrew over a message: ${(qqqq)RAW[1,200]}"; return 1 }
  # a change of the text does redraw (a message may be wiped then: accepted)
  t_step "now running"
  t_drawn "now running" || return 1
}

# A completion listing wins the same way.
test_status_line_completion_list_wins() {
  t_start || return 1
  mkdir -p $DIR/c; : > $DIR/c/aa1; : > $DIR/c/aa2
  t_line "cd ${(q)DIR}/c"; t_expect "PROMPT> " || return 1
  t_bg || return 1
  t_send 'echo aa'; t_send $'\t'
  t_expect "aa1" || return 1
  RAW=""
  t_step "after list"
  zselect -t 40
  t_alive
  [[ $RAW != *$~SPIN* && $RAW != *$'\e[J'* ]] || { REASON="the feed redrew over the list: ${(qqqq)RAW[1,200]}"; return 1 }
  t_send x
  t_drawn "after list" || return 1
}

# The real zsh-autosuggestions (when installed): its suggestion stays, ours is
# after it, and accepting the suggestion does not take our line into the buffer.
test_status_line_with_real_autosuggestions() {
  local as=$REAL_HOME/.oh-my-zsh/custom/plugins/zsh-autosuggestions/zsh-autosuggestions.zsh
  if [[ ! -r $as ]]; then
    print -- "     (zsh-autosuggestions not installed, skipped)"
    return 0
  fi
  t_start "source ${(q)as}" || return 1
  t_line 'echo suggested-text-$((1+1))'; t_expect "suggested-text-2" || return 1
  t_expect "PROMPT> " || return 1
  t_bg || return 1
  t_send 'echo sugg'; zselect -t 20   # (it fetches when no key is queued)
  t_step "next to the suggestion"
  t_po "next to the suggestion" || return 1
  t_show || return 1
  [[ $SHOW_PO == "ested-text-\$((1+1))"$'\n'*"next to the suggestion" ]] || { REASON="POSTDISPLAY ${(qqqq)SHOW_PO}"; return 1 }
  t_send $'\e[C'   # right arrow: accept
  t_show || return 1
  is "$SHOW_BUF" 'echo suggested-text-$((1+1))' "buffer after accepting" || return 1
  contains "$SHOW_PO" "agent${DOT}" "our line is back" || return 1
  lacks "$SHOW_BUF" "agent" || return 1
}

test_status_line_no_feed_without_turn() {
  t_start || return 1
  t_feeds; is "$REPLY" 0 "feeds at start" || return 1
  log_none 'status-feed*' || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello; t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_feeds; is "$REPLY" 0 "feeds after a foreground-ish turn" || return 1
  log_none 'status-feed*' || return 1
}

test_status_line_feed_lifecycle() {
  t_start || return 1
  t_bg || return 1
  t_wait_feeds 1 || return 1
  # watching again: no feed
  t_send $K_TOGGLE; zselect -t 20
  t_wait_feeds 0 || return 1
  # and back to the background: one again, still just one
  t_send $K_TOGGLE; t_expect "PROMPT> " || return 1
  t_wait_feeds 1 || return 1
  t_release
  t_po "✓ reply ready" || return 1
  t_wait_feeds 0 || return 1   # it ended by itself
  t_line exit
  t_wait_dead || return 1
}

test_status_line_feed_stops_on_exit() {
  t_start || return 1
  t_bg || return 1
  t_wait_feeds 1 || return 1
  t_line exit; t_expect "exit again to stop it" || return 1
  t_line exit
  t_wait_dead || return 1
  t_wait_feeds 0 || return 1
}

# ---- review fixes: exit, hooks, feed lifecycle, failures, errors ------------------

# t_exitst: the shell is gone; REPLY is the status it exited with ("ST=n").
t_exitst() {
  t_wait_dead || return 1
  local deadline=$(( EPOCHREALTIME + TIMEOUT ))
  while (( EPOCHREALTIME < deadline )) && [[ ! -s $DIR/exitst ]]; do zselect -t 5; done
  REPLY=$(<$DIR/exitst) 2>/dev/null
}

# t_probe <key> <command>: print "<key>=<output of command>E" and put the
# output in REPLY. The key is split by "" in the typed line, so its echo does
# not match.
t_probe() { # <key> <command producing the value>
  t_line "print -r -- ${1[1]}\"\"${1[2,-1]}=\$($2)\"\"E"
  t_expect "$1=" || return 1
  t_expect "E" || return 1
  local v=$BEFORE
  t_expect "PROMPT> " || return 1
  REPLY=$v
}

# `exit` and `logout` are functions only while a turn runs in the background,
# and removed again when it leaves that state (only if still ours).
test_exit_hooks_only_while_background() {
  t_start || return 1
  t_probe FN 'print ${+functions[exit]}${+functions[logout]}' || return 1
  is "$REPLY" 00 "functions while idle" || return 1
  t_bg || return 1
  t_probe FN 'print ${+functions[exit]}${+functions[logout]}' || return 1
  is "$REPLY" 11 "functions while a turn runs in the background" || return 1
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_send $K_TOGGLE            # agent mode off: a shell prompt
  t_show || return 1
  t_probe FN 'print ${+functions[exit]}${+functions[logout]}' || return 1
  is "$REPLY" 00 "functions after the replay" || return 1
}

test_exit_hook_not_removed_if_not_ours() {
  t_start || return 1
  t_bg || return 1
  t_line 'exit() { print MY''EXIT }'; t_expect "PROMPT> " || return 1
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_send $K_TOGGLE; t_show || return 1
  t_probe FN 'print ${+functions[exit]}' || return 1
  is "$REPLY" 1 "the user's own exit function" || return 1
}

# A foreign `exit` function is never replaced: the warning is lost for it, the
# Ctrl+D path still works.
test_exit_hook_leaves_foreign_function() {
  t_start 'exit() { print MY''EXIT; builtin exit "$@" }' || return 1
  t_bg || return 1
  t_probe FN '[[ $functions[exit] == *MYEXIT* ]] && print ours-not || print replaced' || return 1
  is "$REPLY" ours-not "foreign exit kept" || return 1
}

# $? survives: `false; exit` warns, and the next exit leaves with the status
# `false` set.
test_bg_exit_status_preserved() {
  t_start || return 1
  t_bg || return 1
  t_line 'false; exit'
  t_expect "agent turn running; exit again to stop it" || return 1
  t_alive || { REASON="exited on the first exit"; return 1 }
  t_line 'exit'
  t_exitst || return 1
  is "$REPLY" ST=1 "exit status" || return 1
  # and an explicit one
  t_start || return 1
  t_bg || return 1
  t_line 'exit 7'; t_expect "exit again to stop it" || return 1
  t_line 'exit 7'
  t_exitst || return 1
  is "$REPLY" ST=7 "exit 7" || return 1
}

# In a subshell the guard is off and the status is kept.
test_bg_exit_in_subshell_keeps_status() {
  t_start || return 1
  t_bg || return 1
  t_line '(false; exit); print SUB=$?'
  t_expect 'SUB=1' || return 1
}

# `exit` in a function or a sourced script is the script's, not ours: the shell
# leaves, with that status, without the warning.
test_bg_exit_in_function_exits() {
  t_start || return 1
  t_bg || return 1
  t_line 'die() { exit 4 }; die; print STILL""HERE'
  t_exitst || return 1
  is "$REPLY" ST=4 "status" || return 1
  lacks "$RAW" "exit again to stop it" "warned for a function's exit" || return 1
  lacks "$RAW" "STILLHERE" "ran on after exit" || return 1
}

test_bg_exit_in_sourced_script_exits() {
  t_start || return 1
  print -r -- 'exit 3; print AFTER''EXIT' > $DIR/s.zsh
  t_bg || return 1
  t_line "source ${(q)DIR}/s.zsh"
  t_exitst || return 1
  is "$REPLY" ST=3 "status" || return 1
  lacks "$RAW" "exit again to stop it" "warned for a script's exit" || return 1
  lacks "$RAW" "AFTEREXIT" "ran on after exit" || return 1
}

# The first-exit warning also does not change $?.
test_bg_exit_warning_keeps_status() {
  t_start || return 1
  t_line 'false'; t_expect "PROMPT> " || return 1
  t_bg || return 1
  t_line 'exit'; t_expect "exit again to stop it" || return 1
  t_expect "PROMPT> " || return 1
  t_line 'false; exit'; t_expect "exit again to stop it" || return 1
  t_expect "PROMPT> " || return 1
  t_line 'print RC=$?'; t_expect "RC=1" || return 1
}

# §7.15 (amended): after going background, $? is what it was before the question.
test_bg_status_unchanged_after_detach() {
  t_start || return 1
  t_line 'false'; t_expect "PROMPT> " || return 1
  t_bg || return 1
  t_line 'print R""C=$?'; t_expect 'RC=' || return 1
  is "${OUT[1]}" 1 '$? after the detach' || return 1
}

# The feed is stopped while a command runs (zle is not reading then), so it
# is not in a child's fds or an exec'd shell, and is back at the next prompt.
test_bg_feed_stopped_during_commands() {
  t_start || return 1
  t_bg || return 1
  t_wait_feeds 1 || return 1
  t_line 'sleep 1.5'
  t_wait_feeds 0 || return 1
  t_expect "PROMPT> " || return 1
  t_wait_feeds 1 || return 1
}

test_bg_feed_not_inherited_by_children() {
  [[ -d /proc/self/fd ]] || { print -- "     (no /proc, skipped)"; return 0 }
  t_start || return 1
  # pipes a child has anyway (CI runners hand some to every process)
  t_line "ls -l /proc/self/fd > ${(q)DIR}/fds0"; t_expect "PROMPT> " || return 1
  t_bg || return 1
  t_wait_feeds 1 || return 1
  t_line "ls -l /proc/self/fd > ${(q)DIR}/fds"; t_expect "PROMPT> " || return 1
  local -a before=(${${(M)${(f)"$(<$DIR/fds0)"}:#*pipe:*}##*-> })
  local -a pipes=(${${(M)${(f)"$(<$DIR/fds)"}:#*pipe:*}##*-> })
  pipes=(${pipes:|before})
  (( $#pipes == 0 )) || { REASON="a child has new pipe fds: ${(j:; :)pipes}"; return 1 }
}

test_bg_exec_zsh_leaves_exactly_one_feed() {
  t_start || return 1
  t_bg || return 1
  t_wait_feeds 1 || return 1
  t_line "exec zsh -d -i"
  t_expect "PROMPT> " || return 1
  t_wait_feeds 1 || return 1
  zselect -t 40
  t_wait_feeds 1 || return 1
}

test_bg_feed_gets_parent_pid() {
  t_start || return 1
  t_bg || return 1
  t_wait_feeds 1 || return 1
  local -a p=($(pgrep -f "status-feed --turn-dir $DIR/" 2>/dev/null))
  local cl=$(ps -o args= -p ${p[1]:-0} 2>/dev/null)
  [[ $cl == *" --parent "<-> ]] || { REASON="feed command line: $cl"; return 1 }
}

# ^D and IGNORE_EOF come back as soon as the state leaves background, not at
# the next prompt.
test_bg_ctrl_d_restored_at_once() {
  t_start || return 1
  t_bg || return 1
  t_send $'\x18e'; t_expect "EOF IE<on>" || return 1
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_send $'\x18e'; t_expect "EOF IE<off> N<0>" || return 1
  t_expect " END" || return 1
  contains "$BEFORE" 'delete-char-or-list' "the key's own widget is back" || return 1
}

# A macro (bindkey -s) on ^D is kept: it runs on a non-empty line while a
# turn runs, and is rebound as it was.
test_bg_ctrl_d_macro_preserved() {
  t_start "bindkey -M emacs -s '^D' MACROTEXT" || return 1
  t_bg || return 1
  t_send 'x'; t_send $'\x04'
  t_show || return 1
  is "$SHOW_BUF" xMACROTEXT "the macro on a non-empty line" || return 1
  t_send $'\x15'
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_send $'\x18e'; t_expect "EOF IE<off> N<0>" || return 1
  t_expect " END" || return 1
  contains "$BEFORE" '"^D" "MACROTEXT"' "the macro is rebound" || return 1
}

# zsh-autosuggestions' accept widgets are wrapped only while a turn is in the
# background or ready, and given back when it is cleared.
test_bg_autosuggest_wrapped_only_during_turn() {
  t_start "" "$SUGG_RC" || return 1
  local p='[[ $functions[_zsh_autosuggest_accept] == *_cli_agent_sl_strip* ]] && print Y || print N'
  t_probe WR $p || return 1
  is "$REPLY" N "wrapped while idle" || return 1
  t_bg || return 1
  t_po "agent${DOT}" || return 1
  t_probe WR $p || return 1
  is "$REPLY" Y "not wrapped while a turn runs" || return 1
  t_release
  t_wait_out DONE || return 1
  t_send $K_TOGGLE
  t_expect DONE || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_send $K_TOGGLE; t_show || return 1
  t_probe WR $p || return 1
  is "$REPLY" N "still wrapped after the turn" || return 1
  t_probe WR 'print ${+functions[_zsh_autosuggest_accept]}${+functions[_cli_agent_orig_zsh_autosuggest_accept]}' || return 1
  is "$REPLY" 10 "original function back, no leftover copy" || return 1
}

# No `zle` function shadows the builtin (it broke plugins under no_unset).
test_status_line_does_not_shadow_zle() {
  t_start || return 1
  t_bg || return 1
  t_po "agent${DOT}" || return 1
  t_probe FN 'print ${+functions[zle]}' || return 1
  is "$REPLY" 0 "a zle function exists" || return 1
}

# The reviewer's probe: another plugin's fd handler under no_unset, with our
# status line drawn, must still be able to show its message.
test_status_line_other_plugins_handler_under_no_unset() {
  t_start "" '_h() { emulate -L zsh -o no_unset; zle -F $1; exec {1}<&-; zle -M HANDLER""MSG }' || return 1
  t_bg || return 1
  t_po "agent" || return 1
  t_line 'exec {fd}< <(sleep 1; echo x); zle -F $fd _h'
  t_expect 'PROMPT> ' || return 1
  RAW=""
  zselect -t 200
  t_alive
  _t_clean $RAW
  REASON="raw: ${(qqqq)REPLY[1,300]}"
  [[ $REPLY == *HANDLERMSG* && $REPLY != *"parameter not set"* ]]
}

# The feed redraws only when the displayed text changes: with a constant text
# (waiting: no elapsed time) nothing is redrawn at all.
test_status_line_redraws_only_on_change() {
  t_start || return 1
  t_bg || return 1
  t_step "waiting for another tab"
  t_po "waiting for another tab" || return 1
  zselect -t 10; t_alive
  RAW=""
  zselect -t 60   # 600 ms: three dozen feed lines
  t_alive
  [[ $RAW != *$~SPIN* ]] || { REASON="redrawn without a change: ${(qqqq)RAW[1,200]}"; return 1 }
  t_step "waiting for another tab, still"
  t_drawn "still" || return 1
}

# ---- attach failure (spec 2026-12-07 §7, review) ----------------------------------

# attach could not run (exit 1, or 128+N) while the turn is alive: it is a
# background turn, the status line shows it, and Ctrl+Space works afterwards.
test_bg_attach_failure_with_live_turn() {
  t_start || return 1
  print -r -- 1 > $DIR/state/attach_fail
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line stream
  t_expect "PROMPT> " || return 1
  t_po "agent${DOT}" || return 1
  t_release
  t_po "✓ reply ready" || return 1
  t_send $K_TOGGLE
  t_expect PART2 || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  # 128+N: killed
  zpty -d Z 2>/dev/null
  t_start || return 1
  print -r -- 129 > $DIR/state/attach_fail
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line stream
  t_expect "PROMPT> " || return 1
  t_po "agent${DOT}" || return 1
  t_release
  t_po "✓ reply ready" || return 1
}

# attach failed after the turn ended: the reply is not lost. The state is
# ready, the folder stays, a short error is printed.
test_bg_attach_failure_keeps_unseen_reply() {
  t_start || return 1
  print -r -- 1 > $DIR/state/attach_fail
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line hello
  t_expect "PROMPT> " || return 1
  t_po "✓ reply ready" || return 1
  contains "$RAW" "could not show" "the error" || return 1
  t_turn_dir; [[ -n $REPLY && -e $REPLY/out ]] || { REASON="the folder was cleared"; return 1 }
  t_send $K_TOGGLE
  t_expect "REPLY:hello" || return 1
  t_expect "PROMPT> $MARK_MANUAL" || return 1
  t_turn_dir; [[ -z $REPLY ]] || { REASON="folder left after the replay"; return 1 }
}

# ---- the ask's stderr (review) -----------------------------------------------------

# A turn that vanishes (nothing in status.json) leaves its stderr in D/err,
# a 0600 file; the plugin prints its first lines.
test_bg_vanished_turn_shows_err_file() {
  t_start || return 1
  t_send $K_TOGGLE; t_expect "$MARK_MANUAL" || return 1
  t_line vanish
  t_expect "cli-agent: usage: ask --bad-flags" || return 1
  t_expect "PROMPT> " || return 1
  t_show || return 1
  is "$SHOW_PD" "$MARK_MANUAL " "back in agent mode, the turn over" || return 1
  t_turn_dir; [[ -z $REPLY ]] || { REASON="turn folder left behind"; return 1 }
}

test_bg_err_file_is_private() {
  t_start || return 1
  t_bg || return 1
  t_turn_dir; local d=$REPLY
  [[ -f $d/err ]] || { REASON="no err file in $d"; return 1 }
  zmodload -F zsh/stat b:zstat
  local -a st; zstat -A st +mode $d/err
  is "$(( st[1] & 8#777 ))" "$(( 8#600 ))" "mode of err" || return 1
}

# The plugin no longer signals the turn at exit (a reused pid): the turn stops
# by itself when its parent is gone.
test_bg_exit_does_not_signal_the_turn() {
  t_start || return 1
  t_bg || return 1
  t_line exit; t_expect "exit again to stop it" || return 1
  t_line exit
  t_wait_dead || return 1
  local deadline=$(( EPOCHREALTIME + TIMEOUT ))
  while (( EPOCHREALTIME < deadline )) && ! log_has ask-stopped 2>/dev/null; do zselect -t 5; done
  log_has ask-stopped || return 1
  log_none ask-term || return 1
}

# ---- runner ---------------------------------------------------------------------

t_run_tests zsh "${1-}"
