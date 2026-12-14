# cli-agent bash integration: chat with an AI coding agent at your prompt.
#
#   Ctrl+Space   toggle agent mode (marker "✦ <backend> [<mode>] ❯ ")
#   Shift+Tab    agent mode: next permission mode      (off: unchanged)
#   Alt+A        agent mode: next installed backend    (off: unchanged)
#   Up / Down    agent mode: agent-mode history        (off: unchanged)
#   Ctrl+J       agent mode: insert a newline          (off: unchanged)
#   Alt+Enter    agent mode: insert a newline          (off: unchanged)
#   Enter        agent mode: send the line to the AI
#
# In agent mode: /new, /resume [N], /exit, /agent [name], /mode [name], /help, !cmd runs cmd.
#
# Settings, read when this file is sourced (readline key notation):
#   CLI_AGENT_KEY_TOGGLE   default '\C-@'   (Ctrl+Space)
#   CLI_AGENT_KEY_MODE     default '\e[Z'   (Shift+Tab)
#   CLI_AGENT_KEY_BACKEND  default '\ea'    (Alt+A)
# Exported for `cli-agent doctor` and the key-conflict scan: CLI_AGENT_KEYS,
# the effective bindings ("toggle=... mode=... backend=... newline=...").
# Read at use:
#   CLI_AGENT_COLOR        marker colour, default 208
#   CLI_AGENT_BIN          path of the cli-agent binary
#
# Sourcing spawns no process: the binary is called only when agent mode is
# first turned on (backends, modes), to pre-warm the backend in the background
# (`cli-agent warm` on toggle, on backend switch, after /new and /resume N;
# CLI_AGENT_NO_WARM=1 disables it), and when a line is sent. Sourcing it again
# (`source ~/.bashrc`) keeps the current state, agent mode included.
#
# Needs bash >= 4.4 and readline (not `bash --noediting`). In a non-interactive
# shell it does nothing at all.

# ---- loading guards -------------------------------------------------------------

# Non-interactive (scp, rsync, `bash -c`): export nothing, print nothing.
case $- in
  *i*) ;;
  *) return 0 2>/dev/null || exit 0 ;;
esac

# bash < 4.4: one line, define nothing, and let the rc file keep going.
if (( BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 4) )); then
  printf 'cli-agent: needs bash >= 4.4 (this is %s.%s; on macOS: brew install bash)\n' \
    "${BASH_VERSINFO[0]}" "${BASH_VERSINFO[1]}" >&2
  return 0 2>/dev/null || exit 0
fi

# No line editor (`bash --noediting`): one line, load nothing.
if [[ ! -o emacs && ! -o vi ]]; then
  printf 'cli-agent: needs a line editor (readline); bash --noediting is not supported\n' >&2
  return 0 2>/dev/null || exit 0
fi

# ---- the readline point ---------------------------------------------------------

# READLINE_POINT is a character offset from bash 5.0 on, and a byte offset in
# 4.4 (the oldest version this plugin loads on). The widgets below work in
# characters, so they read and write the point through these two helpers. The
# conversion is a local LC_ALL=C slice: no fork, and the locale is restored
# before the function returns.
_cli_agent_point_unit=0
(( BASH_VERSINFO[0] >= 5 )) && _cli_agent_point_unit=1

# _cli_agent_point_get: set _cli_agent_point to the point, in characters.
_cli_agent_point_get() {
  _cli_agent_point=$READLINE_POINT
  (( _cli_agent_point_unit )) && return 0
  local pre
  local LC_ALL=C
  pre=${READLINE_LINE:0:_cli_agent_point}
  unset -v LC_ALL
  _cli_agent_point=${#pre}
}

# _cli_agent_point_set N: move the point to character offset N.
_cli_agent_point_set() {
  local n=$1
  if (( _cli_agent_point_unit )); then
    READLINE_POINT=$n
    return 0
  fi
  local pre=${READLINE_LINE:0:n}
  local LC_ALL=C
  READLINE_POINT=${#pre}
}

# ---- identity and exports -------------------------------------------------------

# The repo root, for the dev binary. No process: a relative path is resolved
# against $PWD, which is where the rc file sourced it from.
_cli_agent_root=${BASH_SOURCE[0]}
case $_cli_agent_root in
  /*) ;;
  *) _cli_agent_root=$PWD/$_cli_agent_root ;;
esac
_cli_agent_root=${_cli_agent_root%/*}   # .../shell
_cli_agent_root=${_cli_agent_root%/*}   # the repo root

# The plugin/binary protocol number, read by `cli-agent doctor`. Keep it equal
# to doctor.PluginProtocol (a Go test checks that). A plain export: no process.
export CLI_AGENT_PLUGIN_VERSION=1

# Which shell loaded the plugin, and its pid, also for doctor. Child shells
# inherit both, so doctor trusts them only when the pid is its parent's.
export CLI_AGENT_SHELL=bash
export CLI_AGENT_SHELL_PID=$$

# ---- state ----------------------------------------------------------------------

# Every variable is created only if missing, so re-sourcing keeps the state.
[[ -n ${_cli_agent_on+x} ]]       || declare -g  _cli_agent_on=0
[[ -n ${_cli_agent_loaded+x} ]]   || declare -g  _cli_agent_loaded=0
[[ -n ${_cli_agent_backend+x} ]]  || declare -g  _cli_agent_backend=""
[[ -n ${_cli_agent_mode+x} ]]     || declare -g  _cli_agent_mode=""
[[ -n ${_cli_agent_default+x} ]]  || declare -g  _cli_agent_default=""
[[ -n ${_cli_agent_backends+x} ]] || declare -ga _cli_agent_backends=()   # installed
[[ -n ${_cli_agent_known+x} ]]    || declare -ga _cli_agent_known=()      # all
[[ -n ${_cli_agent_modes+x} ]]    || declare -gA _cli_agent_modes=()      # backend -> "m1 m2 ..."
# keys bound only while agent mode is on: saved `bind -p`/`bind -X` lines to restore
[[ -n ${_cli_agent_saved_keys+x} ]]  || declare -ga _cli_agent_saved_keys=()
[[ -n ${_cli_agent_key_toggle+x} ]]  || declare -g  _cli_agent_key_toggle=${CLI_AGENT_KEY_TOGGLE:-'\C-@'}
[[ -n ${_cli_agent_key_mode+x} ]]    || declare -g  _cli_agent_key_mode=${CLI_AGENT_KEY_MODE:-'\e[Z'}
[[ -n ${_cli_agent_key_backend+x} ]] || declare -g  _cli_agent_key_backend=${CLI_AGENT_KEY_BACKEND:-'\ea'}
# 1 when the user set any CLI_AGENT_KEY_* override: only then can a key be
# written in a spelling readline does not print, so only then is the slow byte
# lookup in _cli_agent_bind_line needed.
[[ -n ${_cli_agent_key_overridden+x} ]] || declare -g _cli_agent_key_overridden=0
[[ -n ${CLI_AGENT_KEY_TOGGLE-}${CLI_AGENT_KEY_MODE-}${CLI_AGENT_KEY_BACKEND-} ]] && _cli_agent_key_overridden=1
# a key press, recorded by the readline macro and done in the prompt hook
[[ -n ${_cli_agent_intent+x} ]]      || declare -g  _cli_agent_intent=""
[[ -n ${_cli_agent_saved_line+x} ]]  || declare -g  _cli_agent_saved_line=""
[[ -n ${_cli_agent_saved_point+x} ]] || declare -g  _cli_agent_saved_point=0
[[ -n ${_cli_agent_redraw+x} ]]      || declare -g  _cli_agent_redraw=0
# the line Enter stashed, and this tab's id for the main session
[[ -n ${_cli_agent_msg+x} ]]         || declare -g  _cli_agent_msg=""
[[ -n ${_cli_agent_tab+x} ]]         || declare -g  _cli_agent_tab=""
# the last command line and its status, for the first ask after a command
[[ -n ${_cli_agent_last_cmd+x} ]]    || declare -g  _cli_agent_last_cmd=""
[[ -n ${_cli_agent_last_exit+x} ]]   || declare -g  _cli_agent_last_exit=0
[[ -n ${_cli_agent_ran+x} ]]         || declare -g  _cli_agent_ran=0
# the `history 1` line last seen: a new one means a command ran
[[ -n ${_cli_agent_histline+x} ]]    || declare -g  _cli_agent_histline=""
# the first prompt only records that line: a history file's last line is
# already loaded there, and it never ran in this shell
[[ -n ${_cli_agent_hist_seen+x} ]]   || declare -g  _cli_agent_hist_seen=0
# A command ran: PS0 counts the commands bash is about to run, so a repeated
# command that HISTCONTROL drops from history (ignoredups, ignoreboth) is still
# seen. _cli_agent_nil is set and empty: the expansion prints nothing and is
# safe under set -u.
[[ -n ${_cli_agent_nil+x} ]]         || declare -g  _cli_agent_nil=""
[[ -n ${_cli_agent_cmds+x} ]]        || declare -g  _cli_agent_cmds=0
[[ -n ${_cli_agent_cmds_seen+x} ]]   || declare -g  _cli_agent_cmds_seen=0
# 1 while bash is at a continuation prompt (PS2), where the toggle key does
# nothing: PS2's own expansion sets it, _cli_agent_precmd clears it.
[[ -n ${_cli_agent_ps2+x} ]]         || declare -g  _cli_agent_ps2=0
# 1 when the toggle at PS2 rebound the accept chord and the unstash must put it
# back.
[[ -n ${_cli_agent_ps2_rebound+x} ]] || declare -g  _cli_agent_ps2_rebound=0
# agent-mode history: the entries, the position walked (1..count+1), the draft
[[ -n ${_cli_agent_hist+x} ]]        || declare -ga _cli_agent_hist=()
[[ -n ${_cli_agent_hist_idx+x} ]]    || declare -g  _cli_agent_hist_idx=1
[[ -n ${_cli_agent_hist_draft+x} ]]  || declare -g  _cli_agent_hist_draft=""
# the theme's PS1 (without our marker) and the PS1 we last set
[[ -n ${_cli_agent_base_ps1+x} ]]    || declare -g  _cli_agent_base_ps1=$PS1
[[ -n ${_cli_agent_marker_str+x} ]]  || declare -g  _cli_agent_marker_str=""
[[ -n ${_cli_agent_ps1_set+x} ]]     || declare -g  _cli_agent_ps1_set=$PS1
# messages for the user, printed above the prompt at the end of the hook
[[ -n ${_cli_agent_msgs+x} ]]        || declare -ga _cli_agent_msgs=()
# ble.sh's auto-complete and highlighting, saved while agent mode mutes them
[[ -n ${_cli_agent_ble_muted+x} ]]   || declare -g  _cli_agent_ble_muted=0
[[ -n ${_cli_agent_ble_ac+x} ]]      || declare -g  _cli_agent_ble_ac=""
[[ -n ${_cli_agent_ble_hs+x} ]]      || declare -g  _cli_agent_ble_hs=""
# ble.sh key bindings taken by the plugin, so off can put them back: map, the
# key in readline spelling, and the command the key had before ("" = unbound)
[[ -n ${_cli_agent_ble_saved+x} ]]   || declare -ga _cli_agent_ble_saved=()
[[ -n ${_cli_agent_ble_vi+x} ]]      || declare -g  _cli_agent_ble_vi=""

# The effective keys, for `cli-agent doctor` and the daemon's key scan. Built
# from the variables above: no process.
export CLI_AGENT_KEYS="toggle=$_cli_agent_key_toggle mode=$_cli_agent_key_mode backend=$_cli_agent_key_backend newline=\e\C-m"

# ---- helpers (no line editor needed) --------------------------------------------

# The binary: $CLI_AGENT_BIN, else the repo's bin/cli-agent (dev), else PATH.
# A builtin test only, so resolving it forks nothing. Callers keep REPLY local
# (`local REPLY`) where they can.
_cli_agent_bin() {
  if [[ -n ${CLI_AGENT_BIN-} ]]; then REPLY=$CLI_AGENT_BIN
  elif [[ -x $_cli_agent_root/bin/cli-agent ]]; then REPLY=$_cli_agent_root/bin/cli-agent
  else REPLY=cli-agent
  fi
}

# A message for the user, above the prompt (zsh shows these under the line).
# Queued: the hook prints it after the in-place erase, which would otherwise
# wipe it.
_cli_agent_message() {
  _cli_agent_msgs+=("$1")
}

_cli_agent_flush_msgs() {
  (( ${#_cli_agent_msgs[@]} )) || return 0
  printf '%s\n' "${_cli_agent_msgs[@]}" >&2
  _cli_agent_msgs=()
}

# A string without its leading and trailing blanks. Sets REPLY.
_cli_agent_trim() { # string
  local s=$1
  s=${s#"${s%%[![:space:]]*}"}
  s=${s%"${s##*[![:space:]]}"}
  REPLY=$s
}

# ---- backends and modes (spawned lazily) ----------------------------------------

_cli_agent_load_backends() {
  (( _cli_agent_loaded )) && return 0
  local bin out line REPLY
  _cli_agent_bin; bin=$REPLY
  if ! out=$("$bin" backends 2>/dev/null) || [[ -z $out ]]; then
    _cli_agent_message "cli-agent: cannot run '$bin backends' (is cli-agent installed? set CLI_AGENT_BIN)"
    return 1
  fi
  _cli_agent_backends=() _cli_agent_known=()
  while IFS= read -r line; do
    [[ -n $line ]] || continue
    _cli_agent_known+=("${line%%$'\t'*}")
    [[ ${line#*$'\t'} == installed ]] && _cli_agent_backends+=("${line%%$'\t'*}")
  done <<< "$out"
  _cli_agent_default=${_cli_agent_known[0]-}
  _cli_agent_loaded=1
  return 0
}

_cli_agent_load_modes() { # backend
  [[ -n ${_cli_agent_modes[$1]-} ]] && return 0
  local bin out REPLY
  _cli_agent_bin; bin=$REPLY
  if ! out=$("$bin" modes "$1" 2>/dev/null) || [[ -z $out ]]; then
    _cli_agent_message "cli-agent: cannot list the modes of $1"
    return 1
  fi
  _cli_agent_modes[$1]=${out//$'\n'/ }
  _cli_agent_modes[$1]=${_cli_agent_modes[$1]% }
  return 0
}

# Switch backend; its mode starts at the backend's default (first listed).
_cli_agent_set_backend() { # backend
  _cli_agent_load_modes "$1" || return 1
  _cli_agent_backend=$1
  _cli_agent_mode=${_cli_agent_modes[$1]%% *}
  (( _cli_agent_on )) && _cli_agent_warm
  return 0
}

# Start (or refresh) the conversation's warm backend process in the background,
# so the first message doesn't pay the backend's start-up. Never blocks the
# prompt and never prints. Opt out with CLI_AGENT_NO_WARM=1.
_cli_agent_warm() {
  [[ -n ${CLI_AGENT_NO_WARM-} ]] && return 0
  local bin REPLY
  _cli_agent_bin; bin=$REPLY
  # A subshell has no job control, so no "[1] ..." notice is printed; it exits
  # at once, leaving the process detached.
  ( "$bin" warm --backend "$_cli_agent_backend" --mode "$_cli_agent_mode" </dev/null >/dev/null 2>&1 & )
}

# ---- display --------------------------------------------------------------------

# The marker before the input: "✦ <backend> [<mode>] ❯ ", coloured. Sets REPLY
# to the PS1 fragment ("" when agent mode is off).
_cli_agent_marker() {
  if (( _cli_agent_on )); then
    REPLY="\[\e[1;38;5;${CLI_AGENT_COLOR:-208}m\]✦ $_cli_agent_backend [$_cli_agent_mode] ❯ \[\e[0m\]"
  else
    REPLY=""
  fi
}

# Erase the prompt being left, so the new one replaces it in place. Under
# ble.sh the prompt is drawn by ble itself, so its own hook does the work
# (plan A1 findings): set PS1 and _ble_edit_PS1, then clear the prompt.
_cli_agent_redraw_prompt() {
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_prompt
    _ble_edit_PS1=$PS1
    ble/prompt/clear
    return 0
  fi
  _cli_agent_prompt_rows "$_cli_agent_ps1_set"
  (( REPLY > 0 )) && { printf '\e[%dA\r\e[J' "$REPLY" >/dev/tty; } 2>/dev/null
  return 0
}

# Rows the expanded prompt takes on screen: newlines plus wraps at $COLUMNS,
# with what readline does not count stripped: the \[...\] regions (they become
# \001...\002 when expanded) and any other escape sequence. Sets REPLY.
_cli_agent_prompt_rows() { # ps1
  local e=${1@P} cols=${COLUMNS:-80} n=0 line rest pre post
  (( cols > 0 )) || cols=80
  while [[ $e == *$'\001'*$'\002'* ]]; do
    pre=${e%%$'\001'*} post=${e#*$'\001'}
    e=$pre${post#*$'\002'}
  done
  e=${e//$'\001'/} e=${e//$'\002'/}
  while [[ $e == *$'\e'* ]]; do
    pre=${e%%$'\e'*} post=${e#*$'\e'}
    if [[ $post == \[* ]]; then post=${post#*[a-zA-Z]}
    else post=${post#?}; fi
    e=$pre$post
  done
  rest=$e$'\n'
  while [[ -n $rest ]]; do
    line=${rest%%$'\n'*}
    rest=${rest#*$'\n'}
    if [[ -z $line ]]; then n=$(( n + 1 ))
    else n=$(( n + (${#line} - 1) / cols + 1 )); fi
  done
  REPLY=$n
}

# ---- the toggle key -------------------------------------------------------------

# The key is a readline macro: stash (record the intent, empty the line),
# accept the empty line, then restore the line in the next readline() call.
# The work happens in _cli_agent_precmd (A1 findings).
_cli_agent_stash() {
  # ble.sh replaces readline, so the macro's accept-line never reaches our
  # PROMPT_COMMAND hook: do the work here and repaint through ble instead. The
  # line is left alone, because nothing is accepted: the draft survives.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_toggle
    _cli_agent_redraw_prompt
    return 0
  fi
  # At a continuation prompt (PS2) the toggle does nothing: the line stays and
  # no intent is set. The macro's accept chord is made harmless for the keys
  # still pending (redraw-current-line), and the unstash puts it back. Plain
  # readline function names, never bind -x: bash 4.4's bind -X entries cannot
  # be deleted.
  if (( _cli_agent_ps2 )); then
    local m
    for m in emacs vi-insert vi-command; do
      bind -m $m '"\C-x\C-m": redraw-current-line' 2>/dev/null
    done
    _cli_agent_ps2_rebound=1
    return 0
  fi
  _cli_agent_saved_line=$READLINE_LINE
  _cli_agent_saved_point=$READLINE_POINT
  READLINE_LINE=""
  READLINE_POINT=0
  _cli_agent_intent=toggle
}

_cli_agent_unstash() {
  # The toggle at PS2 rebound the accept chord: put it back and leave the line
  # alone (it was never stashed).
  if (( _cli_agent_ps2_rebound )); then
    local m
    for m in emacs vi-insert vi-command; do
      bind -m $m '"\C-x\C-m": accept-line' 2>/dev/null
    done
    _cli_agent_ps2_rebound=0
    return 0
  fi
  READLINE_LINE=$_cli_agent_saved_line
  READLINE_POINT=$_cli_agent_saved_point
  _cli_agent_saved_line=""
}

# Enter while on: the same stash (record the line, empty it), so the hook sends
# it and the line never runs as a shell command. Off: leave the line alone, so
# the accept-line that follows runs it as usual.
_cli_agent_stash_enter() {
  local st=$?
  (( _cli_agent_on )) || return $st
  # An explicit escape: run the rest as a shell command, stay in agent mode.
  # The line is left for accept-line to run (so it enters history and sets $?).
  local line=${READLINE_LINE#"${READLINE_LINE%%[![:space:]]*}"}
  if [[ $line == '!'* ]]; then
    READLINE_LINE=${line#!}
    _cli_agent_point_set ${#READLINE_LINE}
    return $st
  fi
  _cli_agent_msg=$READLINE_LINE
  READLINE_LINE=""
  READLINE_POINT=0
  # ble.sh: send here, then repaint, as the toggle does.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_send
    _cli_agent_redraw_prompt
    return $st
  fi
  _cli_agent_intent=enter
  return $st
}

# ---- ble.sh key bindings --------------------------------------------------------

# ble.sh keeps the line in its own buffer (_ble_edit_str/_ble_edit_ind), not in
# READLINE_LINE, so a widget copies the buffer in, runs the stash, and copies
# it back (plan A1 findings). The stash functions themselves are unchanged.
# The buffer is put back through ble-edit/content/replace, not by assigning
# _ble_edit_str: a plain assignment leaves ble's dirty range stale, and the
# next repaint then fails in ble/textmap#update (plan A9 findings).
_cli_agent_ble_widget() { # function
  READLINE_LINE=$_ble_edit_str
  READLINE_POINT=$_ble_edit_ind
  "$1"
  if [[ $READLINE_LINE != "$_ble_edit_str" ]]; then
    ble-edit/content/replace 0 "${#_ble_edit_str}" "$READLINE_LINE"
  fi
  (( READLINE_POINT > ${#_ble_edit_str} )) && READLINE_POINT=${#_ble_edit_str}
  _ble_edit_ind=$READLINE_POINT
  (( _ble_edit_mark > ${#_ble_edit_str} )) && _ble_edit_mark=${#_ble_edit_str}
}

# The entry a key has in a map, before the plugin binds it: REPLY is ble's
# keymap entry ("1:ble/widget/accept-line"), empty when the key is unbound.
# ble keeps a map in the array _ble_decode_<map>_kmap_, keyed by the keycode
# ble-decode-kbd computes; the keyseq: spelling is used because it is text, so
# a NUL key (\C-@) survives, and it accepts the readline spelling as it is.
_cli_agent_ble_orig() { # map readline-key
  local m=$1 key=$2 kc
  REPLY=""
  ble-decode-kbd "keyseq:$key" 2>/dev/null; kc=$ret
  [[ -n $kc ]] || return 0
  builtin eval "REPLY=\${_ble_decode_${m}_kmap_[${kc}]-}"
  return 0
}

# Bind a widget in a map, remembering what the key was bound to before, so off
# can put it back. A key that stays bound while agent mode is off (the toggle,
# Enter) passes keep, and a key already bound to one of these widgets is not
# saved again: its original was saved when it was first bound.
_cli_agent_ble_bind() { # map readline-key widget [keep]
  local m=$1 key=$2 w=$3 keep=${4-}
  _cli_agent_ble_orig "$m" "$key"
  if [[ -z $keep && $REPLY != *ble/widget/cli-agent-* ]]; then
    _cli_agent_ble_saved+=("$m"$'\x1f'"$key"$'\x1f'"$REPLY")
  fi
  ble-bind -m "$m" -f "keyseq:$key" "$w" 2>/dev/null
}

# Put the saved ble bindings back (off), each as it was: a widget, a macro or a
# plain command comes back with the flag its entry was stored with, and a key
# that was unbound is unbound again.
_cli_agent_ble_restore() {
  local e m key orig
  for e in "${_cli_agent_ble_saved[@]}"; do
    m=${e%%$'\x1f'*}; e=${e#*$'\x1f'}
    key=${e%%$'\x1f'*}; orig=${e#*$'\x1f'}
    if [[ -z $orig ]]; then
      ble-bind -m "$m" -f "keyseq:$key" - 2>/dev/null
    else
      # The entry is "<flag>:<command>"; -@ stores the command as it is, so a
      # widget, a macro or a plain command comes back exactly as it was.
      ble-bind -m "$m" -@ "keyseq:$key" "${orig#*:}" 2>/dev/null
    fi
  done
  _cli_agent_ble_saved=()
}

# ble.sh wipes the keymaps in its own init, so a bind made while the rc file is
# sourced is gone by the first prompt, and `set -o vi` wipes the vi maps again.
# The binds are therefore (re)made from the first precmd and whenever the
# editing mode changes, where they stick (plan A9 findings).
_cli_agent_ble_install() {
  _cli_agent_bind_toggle
  _cli_agent_bind_enter
  (( _cli_agent_on )) && _cli_agent_bind_agent_keys
  return 0
}

# The widgets, defined once. Each does nothing while agent mode is off, except
# Enter, which must still accept the line: it hands the line to ble's own
# accept-single-line-or-newline, so a command runs as usual.
_cli_agent_ble_widgets() {
  function ble/widget/cli-agent-toggle {
    _cli_agent_ble_widget _cli_agent_stash
  }
  function ble/widget/cli-agent-mode {
    (( _cli_agent_on )) || return 0
    _cli_agent_ble_widget _cli_agent_stash_mode
  }
  function ble/widget/cli-agent-backend {
    (( _cli_agent_on )) || return 0
    _cli_agent_ble_widget _cli_agent_stash_backend
  }
  function ble/widget/cli-agent-enter {
    if (( _cli_agent_on )); then
      _cli_agent_ble_widget _cli_agent_stash_enter
      # !cmd leaves the line for the shell to run (the stash only strips the
      # !), so it is accepted here; a message was sent and the line is empty,
      # so there is nothing to accept.
      [[ -n ${_ble_edit_str-} ]] && ble/widget/accept-single-line-or-newline
      return 0
    fi
    ble/widget/accept-single-line-or-newline
  }
  function ble/widget/cli-agent-newline {
    (( _cli_agent_on )) || return 0
    _cli_agent_ble_widget _cli_agent_insert_newline
  }
  function ble/widget/cli-agent-hist-up {
    (( _cli_agent_on )) || return 0
    _cli_agent_ble_widget _cli_agent_hist_up
  }
  function ble/widget/cli-agent-hist-down {
    (( _cli_agent_on )) || return 0
    _cli_agent_ble_widget _cli_agent_hist_down
  }
}

# Bind the toggle in every map the user may be in: emacs, vi insert, vi
# command. The \C-x sequences are private; \C-x\C-m is accept-line.
_cli_agent_bind_toggle() {
  local m
  # ble.sh replaces readline: a widget sees the line in ble's buffer, so the
  # stash runs inside the sync wrapper and repaints through ble. No macro and
  # no accept-line (the macro's accept-line drew the marker once per step).
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_ble_widgets
    for m in emacs vi_imap vi_nmap; do
      _cli_agent_ble_bind "$m" "$_cli_agent_key_toggle" cli-agent-toggle keep
    done
    return 0
  fi
  for m in emacs vi-insert vi-command; do
    bind -m $m -x '"\C-x\C-a": _cli_agent_stash' 2>/dev/null
    bind -m $m '"\C-x\C-m": accept-line' 2>/dev/null
    bind -m $m -x '"\C-x\C-b": _cli_agent_unstash' 2>/dev/null
    bind -m $m "\"$_cli_agent_key_toggle\": \"\\C-x\\C-a\\C-x\\C-m\\C-x\\C-b\"" 2>/dev/null
  done
}

# Enter: stash, accept the empty line, then send from the hook. Bound in every
# map, so vi insert and command mode send too. The private keys are free ones:
# \C-x\C-e is bash's own edit-and-execute-command, and must keep working.
_cli_agent_bind_enter() {
  local m
  # ble.sh: Enter must still accept the line when agent mode is off, and only a
  # ble widget can do that (a bind -x function cannot accept). On, the widget
  # sends and repaints; off, it hands the line to ble's own accept.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_ble_widgets
    for m in emacs vi_imap vi_nmap; do
      _cli_agent_ble_bind "$m" '\C-m' cli-agent-enter keep
    done
    return 0
  fi
  for m in emacs vi-insert vi-command; do
    bind -m $m -x '"\C-x\C-n": _cli_agent_stash_enter' 2>/dev/null
    bind -m $m '"\C-x\C-m": accept-line' 2>/dev/null
    bind -m $m '"\C-m": "\C-x\C-n\C-x\C-m"' 2>/dev/null
    # A \r typed while the shell is not yet reading keys is translated to a
    # newline by the terminal (ICRNL), so Enter can arrive as Ctrl+J.
    bind -m $m '"\C-j": "\C-x\C-n\C-x\C-m"' 2>/dev/null
  done
}

# ---- keys bound only in agent mode ----------------------------------------------

# A readline key spec -> REPLY, its bytes: \C-x, \M-x, \e, \nnn and \xHH
# expanded, so two spellings of one key compare equal (readline prints \C-T as
# \C-t and \M-a as \341).
_cli_agent_key_bytes() { # key
  local s=$1 out="" c n
  while [[ -n $s ]]; do
    if [[ $s != \\* ]]; then out+=${s:0:1}; s=${s:1}; continue; fi
    s=${s#\\}
    case ${s:0:1} in
      C) s=${s#C-}; c=${s:0:1}; s=${s:1}
         printf -v n '%d' "'$c"
         printf -v c "\\$(printf '%03o' $(( n & 31 )))"; out+=$c ;;
      M) s=${s#M-}; c=${s:0:1}; s=${s:1}
         printf -v n '%d' "'$c"
         printf -v c "\\$(printf '%03o' $(( (n & 255) | 128 )))"; out+=$c ;;
      e) out+=$'\e'; s=${s:1} ;;
      [0-7]) printf -v c "\\${s:0:3}"; out+=$c; s=${s:3} ;;
      x) printf -v c "\\x${s:1:2}"; out+=$c; s=${s:3} ;;
      *) out+=${s:0:1}; s=${s:1} ;;
    esac
  done
  REPLY=$out
}

# Fill the associative array named $1 with key -> line, from the listing lines
# in the array named $2. Built once per map: scanning the listing for every key
# is what made the toggle slow.
_cli_agent_index() { # idxname linesname
  local -n _cli_agent_idx=$1
  local -n _cli_agent_src=$2
  local line k re='^"(([^"\\]|\\.)*)"'
  _cli_agent_idx=()
  for line in "${_cli_agent_src[@]}"; do
    # The key is the first quoted field. bash 5.3 prints a -x line as
    # "key" "cmd", older ones as "key": "cmd"; -p and -s keep the colon.
    # The field can hold an escaped quote or backslash, so it is matched as a
    # run of plain characters and backslash pairs, not cut at the first quote.
    [[ $line =~ $re ]] || continue
    k=${BASH_REMATCH[1]}
    _cli_agent_idx[$k]=$line
  done
}

# The line of `bind -p`/`bind -s`/`bind -X` output for a key, or "" (REPLY).
# The listing is indexed once per map, so a lookup is a hash hit, not a scan.
# The literal spelling is tried first, and it is the only spelling tried unless
# the user set a CLI_AGENT_KEY_* override: the default keys are already written
# as readline prints them, so the byte comparison below would only ever confirm
# the literal miss. An override may be written in the other spelling (\C-T for
# \C-t, \M-a for \341), and then it is found by bytes, so off puts the user's
# binding back instead of removing it. That path is slow (it normalises every
# key of the listing), which is why it is not on the default path.
_cli_agent_bind_line() { # idxname key
  local -n _cli_agent_idx=$1
  local line k kk
  line=${_cli_agent_idx[$2]-}
  [[ -n $line ]] && { REPLY=$line; return 0; }
  (( _cli_agent_key_overridden )) || { REPLY=""; return 1; }
  _cli_agent_key_bytes "$2"; k=$REPLY
  for kk in "${!_cli_agent_idx[@]}"; do
    _cli_agent_key_bytes "$kk"
    [[ $REPLY == "$k" ]] && { REPLY=${_cli_agent_idx[$kk]}; return 0; }
  done
  REPLY=""
  return 1
}

# A quoted string as readline prints it -> REPLY, the raw text. Readline
# prints a control character in a -x command as \C-x (a literal tab is \C-i,
# a newline \C-j), so those spellings are decoded too: the restore must put
# back the character the user wrote, not the two letters C and i.
_cli_agent_unescape() { # quoted
  local s=$1 out="" c
  while [[ $s == *\\* ]]; do
    out+=${s%%\\*}
    s=${s#*\\}
    c=${s:0:1}
    s=${s:1}
    if [[ $c == C && ${s:0:1} == - && ( ${s:1:1} == [@-~] || ${s:1:1} == '?' ) ]]; then
      # \C-? is DEL (0x7f), not 0x1f: readline spells the delete character
      # that way, and every other \C-x is the letter's low five bits.
      if [[ ${s:1:1} == '?' ]]; then
        printf -v c '\177'
      else
        printf -v c '%b' "\\$(printf '%03o' $(( $(printf '%d' "'${s:1:1}") & 31 )))"
      fi
      s=${s:2}
    fi
    out+=$c
  done
  REPLY=$out$s
}

# Remember what a key is bound to in the given maps, so off can put it back
# exactly: a readline command (-p), a macro (-s), a function or command string
# (-x), or nothing at all. One entry per map: kind, map, key, the printed line.
# The maps come first, then --, then the keys: a key is saved only in the maps
# the plugin binds it in, because saving it as unbound elsewhere would make off
# run bind -r there and take the user's own binding away (k and j are bound only
# in vi-command, and a "jk" macro makes plain j a prefix in vi-insert).
_cli_agent_save_keys() { # maps... -- key...
  local m k meta
  local -a maps=()
  local -a p s x
  local -A ip is ix
  while (( $# )) && [[ $1 != -- ]]; do maps+=("$1"); shift; done
  shift
  # readline prints an ESC prefix as \M- when convert-meta is on, and a C/POSIX
  # locale turns that on: the default Up is then "\M-[A", not "\e[A", so the
  # literal lookup of a key the plugin binds would miss and off would unbind it.
  # The listings are captured with convert-meta off, where every key prints as
  # the plugin writes it, and the setting is put back as it was.
  meta=$(bind -v 2>/dev/null | grep -E '^set convert-meta ')
  [[ $meta == 'set convert-meta on' ]] && bind 'set convert-meta off' 2>/dev/null
  for m in "${maps[@]}"; do
    mapfile -t p < <(bind -p -m $m 2>/dev/null)
    mapfile -t s < <(bind -s -m $m 2>/dev/null)
    mapfile -t x < <(bind -X -m $m 2>/dev/null)
    _cli_agent_index ip p
    _cli_agent_index is s
    _cli_agent_index ix x
    for k in "$@"; do
      if _cli_agent_bind_line ip "$k"; then
        _cli_agent_saved_keys+=("p"$'\x1f'"$m"$'\x1f'"$k"$'\x1f'"$REPLY")
      elif _cli_agent_bind_line is "$k"; then
        _cli_agent_saved_keys+=("s"$'\x1f'"$m"$'\x1f'"$k"$'\x1f'"$REPLY")
      elif _cli_agent_bind_line ix "$k"; then
        _cli_agent_saved_keys+=("x"$'\x1f'"$m"$'\x1f'"$k"$'\x1f'"$REPLY")
      else
        _cli_agent_saved_keys+=("n"$'\x1f'"$m"$'\x1f'"$k"$'\x1f'"")
      fi
    done
  done
  [[ $meta == 'set convert-meta on' ]] && bind 'set convert-meta on' 2>/dev/null
}

_cli_agent_save_key() { _cli_agent_save_keys emacs vi-insert vi-command -- "$1"; }

# Put back what _cli_agent_save_key remembered, then forget it.
#
# bash 4.4 keeps the shell-function table entry when the key is rebound or
# unbound: the keymap entry goes back to the user's binding, but `bind -X`
# still lists our function, and the stale entry comes back to life the next
# time the key is bound with -x. An empty command clears it there. 5.x clears
# the entry by itself, so on 5.x this only ever writes an empty command over a
# key that is about to be rebound or unbound anyway; it runs on both versions
# because the check is the same. The saved entries are grouped by map, so the
# -X listing is read once per map, not once per key.
#
# The clears all run before any binding is put back: on 4.4 the function table
# is shared by every map, so a tombstone written for one map would wipe a -x
# command restored in another map for the same key.
_cli_agent_restore_keys() {
  local entry kind m key line val lastm=""
  local re='^"([^"\\]|\\.)*"[[:space:]]*:?[[:space:]]*"(.*)"$'
  local -a x
  local -A ix
  for entry in "${_cli_agent_saved_keys[@]}"; do
    kind=${entry%%$'\x1f'*}; entry=${entry#*$'\x1f'}
    m=${entry%%$'\x1f'*}; entry=${entry#*$'\x1f'}
    key=${entry%%$'\x1f'*}
    [[ $kind == x ]] && continue
    if [[ $m != "$lastm" ]]; then
      lastm=$m
      mapfile -t x < <(bind -X -m $m 2>/dev/null)
      _cli_agent_index ix x
    fi
    _cli_agent_bind_line ix "$key" && bind -m $m -x "\"$key\": \"\"" 2>/dev/null
  done
  for entry in "${_cli_agent_saved_keys[@]}"; do
    kind=${entry%%$'\x1f'*}; entry=${entry#*$'\x1f'}
    m=${entry%%$'\x1f'*}; entry=${entry#*$'\x1f'}
    key=${entry%%$'\x1f'*}; line=${entry#*$'\x1f'}
    case $kind in
      p|s)
        bind -m $m "$line" 2>/dev/null
        ;;
      x)
        # "key": "cmd" (older bash) or "key" "cmd" (5.3): the command is the
        # last quoted field. It can hold an escaped quote, so it is matched,
        # not cut at the first quote.
        if [[ $line =~ $re ]]; then val=${BASH_REMATCH[2]}; else val=""; fi
        _cli_agent_unescape "$val"
        bind -m $m -x "\"$key\": $REPLY" 2>/dev/null
        ;;
      n)
        bind -m $m -r "$key" 2>/dev/null
        ;;
    esac
  done
  _cli_agent_saved_keys=()
}

# ---- the mode and backend keys --------------------------------------------------

# Same stash as the toggle; the work is a mode or backend change (see
# _cli_agent_precmd).
_cli_agent_stash_mode() {
  # ble.sh: as the toggle, the work happens here and the line is left alone.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_cycle_mode
    _cli_agent_redraw_prompt
    return 0
  fi
  _cli_agent_saved_line=$READLINE_LINE
  _cli_agent_saved_point=$READLINE_POINT
  READLINE_LINE=""
  READLINE_POINT=0
  _cli_agent_intent=mode
}

_cli_agent_stash_backend() {
  # ble.sh: as the toggle, the work happens here and the line is left alone.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_cycle_backend
    _cli_agent_redraw_prompt
    return 0
  fi
  _cli_agent_saved_line=$READLINE_LINE
  _cli_agent_saved_point=$READLINE_POINT
  READLINE_LINE=""
  READLINE_POINT=0
  _cli_agent_intent=backend
}

# The next permission mode of the current backend, wrapping. The backend's modes
# are listed once and cached.
_cli_agent_cycle_mode() {
  local -a ms=()
  local i=0 m
  _cli_agent_load_modes "$_cli_agent_backend" || return 1
  read -ra ms <<< "${_cli_agent_modes[$_cli_agent_backend]}"
  (( ${#ms[@]} )) || return 1
  for m in "${ms[@]}"; do
    [[ $m == "$_cli_agent_mode" ]] && break
    i=$(( i + 1 ))
  done
  (( i < ${#ms[@]} )) || i=-1
  _cli_agent_mode=${ms[$(( (i + 1) % ${#ms[@]} ))]}
  _cli_agent_redraw=1
  return 0
}

# The next installed backend, wrapping; its mode starts at its default. With a
# single installed backend there is nothing to cycle: say so.
_cli_agent_cycle_backend() {
  local -a bs=("${_cli_agent_backends[@]}")
  local i=0 b
  if (( ${#bs[@]} == 0 )) || { (( ${#bs[@]} == 1 )) && [[ ${bs[0]} == "$_cli_agent_backend" ]]; }; then
    _cli_agent_message "only $_cli_agent_backend installed"
    return 0
  fi
  for b in "${bs[@]}"; do
    [[ $b == "$_cli_agent_backend" ]] && break
    i=$(( i + 1 ))
  done
  (( i < ${#bs[@]} )) || i=-1
  _cli_agent_set_backend "${bs[$(( (i + 1) % ${#bs[@]} ))]}" || return 0
  _cli_agent_redraw=1
  return 0
}

# The keys are readline macros: stash, accept the empty line, restore the line.
# \C-x\C-c and \C-x\C-d are private; \C-x\C-m is accept-line.
_cli_agent_bind_mode() {
  local m
  # ble.sh: as the toggle, a widget around the stash, which cycles and repaints.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_ble_widgets
    for m in emacs vi_imap vi_nmap; do
      _cli_agent_ble_bind "$m" "$_cli_agent_key_mode" cli-agent-mode
    done
    return 0
  fi
  for m in emacs vi-insert vi-command; do
    bind -m $m -x '"\C-x\C-c": _cli_agent_stash_mode' 2>/dev/null
    bind -m $m '"\C-x\C-m": accept-line' 2>/dev/null
    bind -m $m -x '"\C-x\C-b": _cli_agent_unstash' 2>/dev/null
    bind -m $m "\"$_cli_agent_key_mode\": \"\\C-x\\C-c\\C-x\\C-m\\C-x\\C-b\"" 2>/dev/null
  done
}

_cli_agent_bind_backend() {
  local m
  # ble.sh: as the toggle, a widget around the stash, which cycles and repaints.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_ble_widgets
    for m in emacs vi_imap vi_nmap; do
      _cli_agent_ble_bind "$m" "$_cli_agent_key_backend" cli-agent-backend
    done
    return 0
  fi
  for m in emacs vi-insert vi-command; do
    bind -m $m -x '"\C-x\C-d": _cli_agent_stash_backend' 2>/dev/null
    bind -m $m '"\C-x\C-m": accept-line' 2>/dev/null
    bind -m $m -x '"\C-x\C-b": _cli_agent_unstash' 2>/dev/null
    bind -m $m "\"$_cli_agent_key_backend\": \"\\C-x\\C-d\\C-x\\C-m\\C-x\\C-b\"" 2>/dev/null
  done
}

# ---- agent-mode history ---------------------------------------------------------

_cli_agent_hist_file() {
  if [[ ${XDG_STATE_HOME-} == /* ]]; then REPLY=$XDG_STATE_HOME; else REPLY=$HOME/.local/state; fi
  REPLY=$REPLY/cli-agent/history
}

# "a\\b\nc" -> the raw text, in REPLY (the file's escapes undone). Split on
# the backslash rather than walking the string a character at a time: the walk
# rescans the whole string for every character, which cost about 350 ms on a
# full 1000-entry file at every toggle-on.
_cli_agent_hist_unescape() { # escaped
  local s=$1 out="" c
  while [[ $s == *\\* ]]; do
    out+=${s%%\\*}
    s=${s#*\\}
    c=${s:0:1}
    [[ $c == n ]] && c=$'\n'
    out+=$c
    s=${s:1}
  done
  REPLY=$out$s
}

# One entry per line; backslashes and newlines escaped as \\ and \n. The file
# is shared with the zsh plugin, so the format is zsh's.
_cli_agent_hist_load() {
  local REPLY line
  _cli_agent_hist_file
  _cli_agent_hist=()
  if [[ -r $REPLY ]]; then
    while IFS= read -r line || [[ -n $line ]]; do
      [[ -n $line ]] || continue
      _cli_agent_hist_unescape "$line"
      _cli_agent_hist+=("$REPLY")
    done < "$REPLY"
  fi
  _cli_agent_hist_idx=$(( ${#_cli_agent_hist[@]} + 1 ))
  _cli_agent_hist_draft=""
}

# Append an entry, then keep the last 1000. The dir is 0700 and the file 0600
# (umask, so no chmod process); a write that fails is not worth a message. The
# trim writes a temp file and renames it over the old one, as zsh does: another
# shell appending at that moment sees either the old file or the new one, never
# a half-written one.
_cli_agent_hist_add() { # msg
  local msg=$1 file dir REPLY esc line
  _cli_agent_hist+=("$msg")
  _cli_agent_hist_file; file=$REPLY; dir=${file%/*}
  if [[ ! -d $dir ]]; then
    ( umask 077; mkdir -p "$dir" ) 2>/dev/null || return 0
  fi
  if [[ ! -e $file ]]; then
    ( umask 077; : >> "$file" ) 2>/dev/null || return 0
  fi
  esc=${msg//\\/\\\\}
  esc=${esc//$'\n'/\\n}
  printf '%s\n' "$esc" >> "$file" 2>/dev/null || return 0
  local -a lines=()
  while IFS= read -r line || [[ -n $line ]]; do lines+=("$line"); done < "$file"
  if (( ${#lines[@]} > 1000 )); then
    ( umask 077; printf '%s\n' "${lines[@]: -1000}" > "$file.tmp.$$" ) 2>/dev/null || return 0
    mv -f "$file.tmp.$$" "$file" 2>/dev/null || rm -f "$file.tmp.$$" 2>/dev/null
  fi
}

# readline's up-line/down-line for a multi-line buffer: move the point a line,
# keeping the column. Status 1 when there is no line that way.
_cli_agent_hist_line_up() {
  _cli_agent_point_get
  local before=${READLINE_LINE:0:_cli_agent_point}
  [[ $before == *$'\n'* ]] || return 1
  local tail=${before##*$'\n'} rest=${before%$'\n'*} rtail
  rtail=${rest##*$'\n'}
  local start=$(( ${#rest} - ${#rtail} )) col=${#tail}
  (( col > ${#rtail} )) && col=${#rtail}
  _cli_agent_point_set $(( start + col ))
  return 0
}

_cli_agent_hist_line_down() {
  _cli_agent_point_get
  local after=${READLINE_LINE:_cli_agent_point}
  [[ $after == *$'\n'* ]] || return 1
  local before=${READLINE_LINE:0:_cli_agent_point} btail col anext rest nline
  btail=${before##*$'\n'}; col=${#btail}
  anext=${after%%$'\n'*}
  local next_start=$(( _cli_agent_point + ${#anext} + 1 ))
  rest=${after#*$'\n'}; nline=${rest%%$'\n'*}
  (( col > ${#nline} )) && col=${#nline}
  _cli_agent_point_set $(( next_start + col ))
  return 0
}

# Up/Down walk the agent's own history while on (off, the key is restored, so
# the shell's own history is back). A buffer with a newline moves the cursor
# first, as in zsh; the draft line comes back after the newest entry.
_cli_agent_hist_up() {
  _cli_agent_point_get
  local before=${READLINE_LINE:0:_cli_agent_point}
  [[ $before == *$'\n'* ]] && { _cli_agent_hist_line_up && return 0; }
  (( _cli_agent_hist_idx > 1 )) || return 0
  (( _cli_agent_hist_idx > ${#_cli_agent_hist[@]} )) && _cli_agent_hist_draft=$READLINE_LINE
  (( _cli_agent_hist_idx-- ))
  READLINE_LINE=${_cli_agent_hist[_cli_agent_hist_idx-1]}
  _cli_agent_point_set ${#READLINE_LINE}
}

_cli_agent_hist_down() {
  _cli_agent_point_get
  local after=${READLINE_LINE:_cli_agent_point}
  [[ $after == *$'\n'* ]] && { _cli_agent_hist_line_down && return 0; }
  (( _cli_agent_hist_idx <= ${#_cli_agent_hist[@]} )) || return 0
  (( _cli_agent_hist_idx++ ))
  if (( _cli_agent_hist_idx > ${#_cli_agent_hist[@]} )); then
    READLINE_LINE=$_cli_agent_hist_draft
  else
    READLINE_LINE=${_cli_agent_hist[_cli_agent_hist_idx-1]}
  fi
  _cli_agent_point_set ${#READLINE_LINE}
}

# Ctrl+J and Alt+Enter: a newline at the point, while on (off, they are
# restored: Ctrl+J is accept-line again).
_cli_agent_insert_newline() {
  _cli_agent_point_get
  READLINE_LINE="${READLINE_LINE:0:_cli_agent_point}"$'\n'"${READLINE_LINE:_cli_agent_point}"
  _cli_agent_point_set $(( _cli_agent_point + 1 ))
}

_cli_agent_bind_history() {
  local m
  # ble.sh: the history and newline keys are widgets too, so they see the line
  # in ble's buffer. k and j are bound in vi_nmap only, as in readline.
  if [[ -n ${BLE_VERSION-} ]]; then
    _cli_agent_ble_widgets
    for m in emacs vi_imap vi_nmap; do
      _cli_agent_ble_bind "$m" '\e[A' cli-agent-hist-up
      _cli_agent_ble_bind "$m" '\eOA' cli-agent-hist-up
      _cli_agent_ble_bind "$m" '\e[B' cli-agent-hist-down
      _cli_agent_ble_bind "$m" '\eOB' cli-agent-hist-down
      _cli_agent_ble_bind "$m" '\C-j' cli-agent-newline
      _cli_agent_ble_bind "$m" '\e\C-m' cli-agent-newline
    done
    _cli_agent_ble_bind vi_nmap 'k' cli-agent-hist-up
    _cli_agent_ble_bind vi_nmap 'j' cli-agent-hist-down
    return 0
  fi
  for m in emacs vi-insert vi-command; do
    bind -m $m -x '"\e[A": _cli_agent_hist_up' 2>/dev/null
    bind -m $m -x '"\eOA": _cli_agent_hist_up' 2>/dev/null
    bind -m $m -x '"\e[B": _cli_agent_hist_down' 2>/dev/null
    bind -m $m -x '"\eOB": _cli_agent_hist_down' 2>/dev/null
    bind -m $m -x '"\C-j": _cli_agent_insert_newline' 2>/dev/null
    bind -m $m -x '"\e\C-m": _cli_agent_insert_newline' 2>/dev/null
  done
  # vi command mode: k and j walk the agent history, as in zsh. They are the
  # shell's previous-history and next-history there, so off puts those back.
  bind -m vi-command -x '"k": _cli_agent_hist_up' 2>/dev/null
  bind -m vi-command -x '"j": _cli_agent_hist_down' 2>/dev/null
}

# Every key that exists only in agent mode. Called on toggle-on and again at
# load when agent mode is already on: re-sourcing rebinds Enter (and with it
# \C-j) in every map, so the agent-mode keys go back on top of it.
_cli_agent_bind_agent_keys() {
  _cli_agent_bind_mode
  _cli_agent_bind_backend
  _cli_agent_bind_history
}

# ble.sh's own auto-complete and syntax highlighting are muted while agent mode
# is on, and put back exactly on off (plan A9). ble reads an option from its
# bleopt_* variable, where "" means "the default", so the values are saved as
# they are and written back as they were: a user who set an option keeps their
# setting, and one who left it at the default gets the default back. Only under
# ble.sh: without it the variables do not exist and nothing is touched.
_cli_agent_ble_mute() { # 1 = mute, 0 = restore
  [[ -n ${BLE_VERSION-} ]] || return 0
  if (( $1 )); then
    _cli_agent_ble_ac=${bleopt_complete_auto_complete-}
    _cli_agent_ble_hs=${bleopt_highlight_syntax-}
    _cli_agent_ble_muted=1
    bleopt complete_auto_complete=
    bleopt highlight_syntax=
  elif (( ${_cli_agent_ble_muted:-0} )); then
    _cli_agent_ble_muted=0
    bleopt complete_auto_complete=$_cli_agent_ble_ac
    bleopt highlight_syntax=$_cli_agent_ble_hs
  fi
  return 0
}

# ---- agent mode -----------------------------------------------------------------

# Leave agent mode: the marker goes, ble's own options and keys come back. One
# function, so the toggle and /exit turn off the same way (a /exit that skipped
# the ble restore left auto-complete and highlighting off, and the next
# toggle-on saved the emptied values as the user's).
_cli_agent_turn_off() {
  _cli_agent_on=0
  _cli_agent_ble_mute 0
  _cli_agent_restore_keys
  _cli_agent_ble_restore
}

_cli_agent_toggle() {
  if (( _cli_agent_on )); then
    _cli_agent_turn_off
  else
    _cli_agent_turn_on || return 0
  fi
  _cli_agent_redraw=1
  return 0
}

_cli_agent_turn_on() {
  _cli_agent_load_backends || return 1
  if [[ -z $_cli_agent_backend ]]; then
    _cli_agent_set_backend "$_cli_agent_default" || return 1
  fi
  _cli_agent_on=1
  _cli_agent_ble_mute 1
  _cli_agent_warm
  _cli_agent_hist_load
  _cli_agent_save_keys emacs vi-insert vi-command -- \
    "$_cli_agent_key_mode" "$_cli_agent_key_backend" \
    '\e[A' '\eOA' '\e[B' '\eOB' '\C-j' '\e\C-m' \
    '\C-x\C-c' '\C-x\C-b' '\C-x\C-d'
  _cli_agent_save_keys vi-command -- 'k' 'j'
  _cli_agent_bind_agent_keys
  _cli_agent_keys_notice
  return 0
}

# Key conflicts (the daemon's daily scan writes keymap-bash.sig, a signature of
# the conflict set; "none" when there are none). On toggle-on, if it differs
# from the last one we mentioned (keymap-bash.warned), say so once and remember
# it. Only bash builtins: no process, and no scan here.
_cli_agent_keys_notice() {
  local dir sig warned
  if [[ ${XDG_STATE_HOME-} == /* ]]; then dir=$XDG_STATE_HOME; else dir=$HOME/.local/state; fi
  dir=$dir/cli-agent
  [[ -r $dir/keymap-bash.sig ]] || return 0
  read -r sig < "$dir/keymap-bash.sig" 2>/dev/null
  [[ -n $sig ]] || return 0
  [[ -r $dir/keymap-bash.warned ]] && read -r warned < "$dir/keymap-bash.warned" 2>/dev/null
  [[ $sig == "$warned" ]] && return 0
  printf '%s\n' "$sig" > "$dir/keymap-bash.warned" 2>/dev/null
  [[ $sig == none ]] && return 0
  _cli_agent_message "cli-agent: a key is taken by your terminal or the system. Run: cli-agent doctor"
}

# ---- the prompt hooks -----------------------------------------------------------

# ---- slash commands -------------------------------------------------------------

# Run `cli-agent <args>` below the typed line. These commands ask nothing, so
# their input is /dev/null.
_cli_agent_run() {
  local bin REPLY
  _cli_agent_bin; bin=$REPLY
  "$bin" "$@" </dev/null
}

# The help text, as in zsh (_cli_agent_help).
_cli_agent_help() {
  _cli_agent_message "cli-agent: agent mode — Enter sends the line to $_cli_agent_backend
  Ctrl+Space  leave agent mode        Shift+Tab  next mode
  Alt+A       next backend            Up/Down    agent history
  /new         new conversation       /exit      leave agent mode
  /resume      list conversations     /resume N  switch to number N
  /agent NAME  switch backend         /mode NAME switch mode
  !cmd         run cmd in the shell   /help      this help"
}

# /agent [name]: list, switch, or say why not, with zsh's wording.
_cli_agent_slash_agent() { # name
  if [[ -z $1 ]]; then
    _cli_agent_message "backends: ${_cli_agent_backends[*]} (current: $_cli_agent_backend)"
  elif [[ " ${_cli_agent_backends[*]} " == *" $1 "* ]]; then
    _cli_agent_set_backend "$1"
  elif [[ " ${_cli_agent_known[*]} " == *" $1 "* ]]; then
    _cli_agent_message "cli-agent: $1 is not installed (see: cli-agent backends)"
  else
    _cli_agent_message "cli-agent: unknown backend: $1"
  fi
}

# /mode [name]: list, switch, or say why not, with zsh's wording.
_cli_agent_slash_mode() { # name
  local -a m=(${_cli_agent_modes[$_cli_agent_backend]})
  if [[ -z $1 ]]; then
    _cli_agent_message "modes: ${m[*]} (current: $_cli_agent_mode)"
  elif [[ " ${m[*]} " == *" $1 "* ]]; then
    _cli_agent_mode=$1
  else
    _cli_agent_message "cli-agent: unknown mode for $_cli_agent_backend: $1 (modes: ${m[*]})"
  fi
}

# This tab's id for the main session: <shell pid>:<tty path>, the form
# internal/cli/tabenv.go accepts. Looked up once and cached: `tty` is a process.
_cli_agent_tab_id() {
  if [[ -z $_cli_agent_tab ]]; then
    local t
    t=$(tty </dev/tty 2>/dev/null)
    _cli_agent_tab=$$:$t
  fi
  REPLY=$_cli_agent_tab
}

# The last line of an expanded prompt, escapes kept: what to reprint before the
# message. Sets REPLY.
_cli_agent_prompt_last_line() { # ps1
  local e=${1@P}
  e=${e//$'\001'/} e=${e//$'\002'/}
  REPLY=${e##*$'\n'}
}

# Send the stashed line to the agent, below it, then give back a fresh agent
# line. The line is never run as a shell command (spec §4). Slash commands run
# locally, as in zsh (_cli_agent_accept); any other /x goes to the AI.
_cli_agent_send() {
  local msg=$_cli_agent_msg REPLY
  _cli_agent_msg=""
  local line
  _cli_agent_trim "$msg"; line=$REPLY
  [[ -n $line ]] || return 0   # a blank line does nothing
  _cli_agent_hist_add "$msg"
  _cli_agent_hist_idx=$(( ${#_cli_agent_hist[@]} + 1 ))
  _cli_agent_hist_draft=""
  # The line was emptied before the accept, so the prompt line on screen is
  # bare: erase it and reprint it with the message, so the question stays
  # visible and the reply starts below it (plan A6).
  _cli_agent_redraw_prompt
  _cli_agent_prompt_last_line "$_cli_agent_ps1_set"
  printf '%s%s\n' "$REPLY" "$msg" >&2
  # The argument of a slash command: what follows its /word.
  local arg=""
  [[ $line =~ ^/[a-z]+[[:space:]]*(.*)$ ]] && arg=${BASH_REMATCH[1]}
  case $line in
    /new)
      _cli_agent_run reset --backend "$_cli_agent_backend"
      _cli_agent_warm
      return 0 ;;
    /resume)
      _cli_agent_run resume --backend "$_cli_agent_backend"
      return 0 ;;
    /resume[[:space:]]*)
      _cli_agent_run resume --backend "$_cli_agent_backend" "$arg"
      _cli_agent_warm
      return 0 ;;
    /exit)
      _cli_agent_turn_off
      return 0 ;;
    /help)
      _cli_agent_help
      return 0 ;;
    /agent|/agent[[:space:]]*)
      _cli_agent_slash_agent "$arg"
      return 0 ;;
    /mode|/mode[[:space:]]*)
      _cli_agent_slash_mode "$arg"
      return 0 ;;
  esac
  local bin
  _cli_agent_bin; bin=$REPLY
  _cli_agent_tab_id
  local -x CLI_AGENT_TAB=$REPLY
  if (( _cli_agent_ran )); then
    local -x CLI_AGENT_LAST_CMD=$_cli_agent_last_cmd CLI_AGENT_LAST_EXIT=$_cli_agent_last_exit
    _cli_agent_ran=0
  fi
  # Ctrl+C reaches cli-agent (it stops the backend and exits 130). The trap
  # keeps bash from aborting the hook on SIGINT; the previous one comes back.
  local saved_int
  saved_int=$(trap -p INT)
  trap ':' INT
  # Under ble.sh the terminal belongs to ble's line editor: hand it back to the
  # shell for the reply, then take it again (plan A1 findings; ble's own
  # external-command path does the same in ble-edit/exec:gexec).
  local ble_term=0
  if [[ -n ${BLE_VERSION-} ]]; then
    ble/term/leave
    ble/util/buffer.flush >&2
    ble_term=1
  fi
  # Keys typed during the reply are thrown away, and not echoed.
  local saved_tty
  saved_tty=$(stty -g 2>/dev/null)
  [[ -n $saved_tty ]] && stty -echo 2>/dev/null
  printf '%s' "$msg" | "$bin" ask --stdin --backend "$_cli_agent_backend" --mode "$_cli_agent_mode"
  local st=$?
  if [[ -n $saved_tty ]]; then
    while IFS= read -r -s -n 1 -t 0.01 _ </dev/tty; do :; done
    stty "$saved_tty" 2>/dev/null
  fi
  if (( ble_term )); then
    ble/term/enter
    ble/edit/clear-command-layout
  fi
  if [[ -n $saved_int ]]; then eval "$saved_int"; else trap - INT; fi
  return $st
}

# _cli_agent_precmd runs first in PROMPT_COMMAND, before the user's own entries:
# it does the work of a key press and erases the prompt being left.
_cli_agent_precmd() {
  local st=$?   # must be first: the status of the user's command
  _cli_agent_ps2=0
  local intent=$_cli_agent_intent
  _cli_agent_intent=""
  # ble.sh: the keymaps are wiped by ble's own init and again by a change of
  # editing mode, so the binds are made here, after the wipe, and remade when
  # the mode changes (plan A9 findings).
  if [[ -n ${BLE_VERSION-} ]]; then
    local vi=0
    [[ -o vi ]] && vi=1
    if [[ ${_cli_agent_ble_vi-} != "$vi" ]]; then
      _cli_agent_ble_vi=$vi
      _cli_agent_ble_install
    fi
  fi
  # A command ran since the last prompt: the first ask after it carries its
  # line and status, as in zsh (_cli_agent_ran). `history 1` is compared whole,
  # not by its number: bash 4.4 leaves HISTCMD at 1 inside PROMPT_COMMAND, and
  # its first prompt has no history at all. The PS0 counter catches a repeated
  # command that HISTCONTROL drops from history (ignoredups, ignoreboth): there
  # `history 1` does not change, but the counter moves.
  local h ran=0
  h=$(history 1)
  (( _cli_agent_cmds != _cli_agent_cmds_seen )) && ran=1
  _cli_agent_cmds_seen=$_cli_agent_cmds
  # The first prompt only records the line: a history file's last line is
  # already loaded there, and it never ran in this shell.
  if (( ! _cli_agent_hist_seen )); then
    _cli_agent_histline=$h
    _cli_agent_hist_seen=1
  elif (( ran )) || [[ $h != "$_cli_agent_histline" ]]; then
    _cli_agent_histline=$h
    # "  501  echo hi": the number, then the line as typed
    [[ $h =~ ^[[:space:]]*[0-9]+[[:space:]]+(.*)$ ]] && _cli_agent_last_cmd=${BASH_REMATCH[1]}
    _cli_agent_last_exit=$st
    _cli_agent_ran=1
  fi
  case $intent in
    toggle) _cli_agent_toggle ;;
    enter) _cli_agent_send ;;
    mode) _cli_agent_cycle_mode ;;
    backend) _cli_agent_cycle_backend ;;
  esac
  # Start of a new line: the history position goes back to the newest entry and
  # the draft is dropped, as in zsh (_cli_agent_fresh_line). An abandoned walk
  # (Ctrl+C, a command) must not leave the index behind for the next line. A
  # mode or backend cycle is not a new line: its macro accepts an empty line and
  # restores the buffer, so the walk and the draft carry on.
  if (( _cli_agent_on )) && [[ $intent != mode && $intent != backend ]]; then
    _cli_agent_hist_idx=$(( ${#_cli_agent_hist[@]} + 1 ))
    _cli_agent_hist_draft=""
  fi
  # A key press changed the prompt: erase the prompt being left, straight to
  # the tty and once, so the new one replaces it in place (A1 findings).
  if (( _cli_agent_redraw )); then
    _cli_agent_redraw=0
    _cli_agent_redraw_prompt
  fi
  _cli_agent_flush_msgs
  return $st
}

# _cli_agent_prompt runs last, after the user's entries: PS1 for the prompt
# about to be drawn, with the marker when agent mode is on. A theme that sets
# PS1 at each prompt (starship and the like) keeps its PS1 as the base.
_cli_agent_prompt() {
  local st=$?
  # ble.sh draws the prompt from _ble_edit_PS1 and puts a placeholder in PS1
  # while a command runs, so under ble the theme's prompt is read from
  # _ble_edit_PS1 and written back to both (plan A9 findings).
  local base=$PS1
  # ble keeps the prompt it draws in _ble_edit_PS1, but only once it has taken
  # the prompt over: _ble_edit_PS1_adjusted is ble's own flag for that, and
  # until it is set _ble_edit_PS1 still holds ble's default '\s-\v\$ '. A user
  # who replaces PROMPT_COMMAND with their own array drops ble's attach entry,
  # so the flag stays empty and PS1 is the prompt to use.
  local ble_prompt=0
  [[ -n ${BLE_VERSION-} && -n ${_ble_edit_PS1_adjusted-} ]] && ble_prompt=1
  ((ble_prompt)) && base=$_ble_edit_PS1
  if [[ $base == "$_cli_agent_ps1_set" ]]; then
    base=$_cli_agent_base_ps1
  elif [[ -n $_cli_agent_marker_str && $base == *"$_cli_agent_marker_str" ]]; then
    base=${base%"$_cli_agent_marker_str"}
  fi
  _cli_agent_base_ps1=$base
  _cli_agent_marker
  _cli_agent_marker_str=$REPLY
  _cli_agent_ps1_set=$base$REPLY
  PS1=$_cli_agent_ps1_set
  ((ble_prompt)) && _ble_edit_PS1=$_cli_agent_ps1_set
  return $st
}

# PS0 counts the commands bash is about to run, so a repeated command that
# HISTCONTROL drops from history is still seen; PS2 marks a continuation
# prompt, where the toggle key does nothing. Both are invisible expansions (no
# process), and only with promptvars on: off, bash would print the text
# literally. A user's own text stays, and re-sourcing adds neither twice.
_cli_agent_install_prompts() {
  shopt -q promptvars || return 0
  local ps0='${_cli_agent_nil:$(( _cli_agent_cmds++ )):0}'
  local ps2='${_cli_agent_nil:$(( _cli_agent_ps2=1 )):0}'
  [[ ${PS0-} == *"$ps0"* ]] || PS0=${PS0-}$ps0
  # PS2 unset means bash's own default, "> ": keep it, or the continuation
  # prompt would go blank.
  if [[ ${PS2-} != *"$ps2"* ]]; then
    [[ -n ${PS2+x} ]] || PS2='> '
    PS2=$ps2$PS2
  fi
  return 0
}

_cli_agent_install_precmd() {
  local -a pc=()
  local e s
  local re_first='(^|;)[[:space:]]*_cli_agent_precmd([[:space:]]*;|$)'
  local re_last='(^|;)[[:space:]]*_cli_agent_prompt([[:space:]]*;|$)'
  local is_array=0 have_first=0 have_last=0
  # ${PROMPT_COMMAND@a} is "a" for an array and "" for a string (or unset):
  # a builtin test, so installing the hooks forks nothing.
  [[ ${PROMPT_COMMAND@a} == *a* ]] && is_array=1
  if (( is_array )); then
    pc=("${PROMPT_COMMAND[@]}")
  elif [[ -n ${PROMPT_COMMAND-} ]]; then
    pc=("$PROMPT_COMMAND")
  fi
  # Already installed, as its own entry or inside a user's string: leave it.
  for e in "${pc[@]}"; do
    [[ $e =~ $re_first ]] && have_first=1
    [[ $e =~ $re_last ]] && have_last=1
  done
  if (( is_array )); then
    (( have_first )) || pc=(_cli_agent_precmd "${pc[@]}")
    (( have_last )) || pc+=(_cli_agent_prompt)
    PROMPT_COMMAND=("${pc[@]}")
  else
    s=${pc[0]-}
    # A user's string may end in blanks and semicolons ("history -a;"): joined
    # as it is, it makes ";;", which bash rejects at every prompt. Strip them
    # first; the entries are separated by one "; ".
    local trim='[[:blank:];]'
    while [[ $s == *$trim ]]; do s=${s%$trim}; done
    (( have_first )) || s="_cli_agent_precmd${s:+; $s}"
    (( have_last )) || s="${s:+$s; }_cli_agent_prompt"
    PROMPT_COMMAND=$s
  fi
  _cli_agent_install_prompts
  return 0
}

if [[ -n ${BLE_VERSION-} ]]; then
  # ble.sh wipes the keymaps in its own init, so a bind made here is gone by
  # the first prompt: the widgets are defined now and the binds are made from
  # the first precmd (plan A9 findings).
  _cli_agent_ble_widgets
else
  _cli_agent_bind_toggle
  _cli_agent_bind_enter
  # Re-sourced while agent mode is on: Enter was just rebound, so put the
  # agent-mode keys back on top of it.
  (( _cli_agent_on )) && _cli_agent_bind_agent_keys
fi
_cli_agent_install_precmd
