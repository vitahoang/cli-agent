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
# the theme's PS1 (without our marker) and the PS1 we last set
[[ -n ${_cli_agent_base_ps1+x} ]]    || declare -g  _cli_agent_base_ps1=$PS1
[[ -n ${_cli_agent_marker_str+x} ]]  || declare -g  _cli_agent_marker_str=""
[[ -n ${_cli_agent_ps1_set+x} ]]     || declare -g  _cli_agent_ps1_set=$PS1
# messages for the user, printed above the prompt at the end of the hook
[[ -n ${_cli_agent_msgs+x} ]]        || declare -ga _cli_agent_msgs=()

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

# Rows the expanded prompt takes on screen: newlines plus wraps at $COLUMNS,
# with what readline does not count stripped: the \[...\] regions (they become
# \001...\002 when expanded) and any other escape sequence. Sets REPLY.
_cli_agent_prompt_rows() { # ps1
  local e=${1@P} cols=${COLUMNS:-80} n=0 line rest pre post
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
  _cli_agent_saved_line=$READLINE_LINE
  _cli_agent_saved_point=$READLINE_POINT
  READLINE_LINE=""
  READLINE_POINT=0
  _cli_agent_intent=toggle
}

_cli_agent_unstash() {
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
    READLINE_POINT=${#READLINE_LINE}
    return $st
  fi
  _cli_agent_msg=$READLINE_LINE
  READLINE_LINE=""
  READLINE_POINT=0
  _cli_agent_intent=enter
  return $st
}

# Bind the toggle in every map the user may be in: emacs, vi insert, vi
# command. The \C-x sequences are private; \C-x\C-m is accept-line.
_cli_agent_bind_toggle() {
  local m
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
  for m in emacs vi-insert vi-command; do
    bind -m $m -x '"\C-x\C-n": _cli_agent_stash_enter' 2>/dev/null
    bind -m $m '"\C-x\C-m": accept-line' 2>/dev/null
    bind -m $m '"\C-m": "\C-x\C-n\C-x\C-m"' 2>/dev/null
    # A \r typed while the shell is not yet reading keys is translated to a
    # newline by the terminal (ICRNL), so Enter can arrive as Ctrl+J.
    bind -m $m '"\C-j": "\C-x\C-n\C-x\C-m"' 2>/dev/null
  done
}

# ---- agent mode -----------------------------------------------------------------

_cli_agent_toggle() {
  if (( _cli_agent_on )); then
    _cli_agent_on=0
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
  _cli_agent_warm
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
  # The line was emptied before the accept, so the prompt line on screen is
  # bare: erase it and reprint it with the message, so the question stays
  # visible and the reply starts below it (plan A6).
  _cli_agent_prompt_rows "$_cli_agent_ps1_set"
  (( REPLY > 0 )) && { printf '\e[%dA\r\e[J' "$REPLY" >/dev/tty; } 2>/dev/null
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
      _cli_agent_on=0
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
  if [[ -n $saved_int ]]; then eval "$saved_int"; else trap - INT; fi
  return $st
}

# _cli_agent_precmd runs first in PROMPT_COMMAND, before the user's own entries:
# it does the work of a key press and erases the prompt being left.
_cli_agent_precmd() {
  local st=$?   # must be first: the status of the user's command
  local intent=$_cli_agent_intent
  _cli_agent_intent=""
  # A command ran since the last prompt: the first ask after it carries its
  # line and status, as in zsh (_cli_agent_ran). `history 1` is compared whole,
  # not by its number: bash 4.4 leaves HISTCMD at 1 inside PROMPT_COMMAND, and
  # its first prompt has no history at all.
  local h
  h=$(history 1)
  if [[ $h != "$_cli_agent_histline" ]]; then
    _cli_agent_histline=$h
    # "  501  echo hi": the number, then the line as typed
    [[ $h =~ ^[[:space:]]*[0-9]+[[:space:]]+(.*)$ ]] && _cli_agent_last_cmd=${BASH_REMATCH[1]}
    _cli_agent_last_exit=$st
    _cli_agent_ran=1
  fi
  case $intent in
    toggle) _cli_agent_toggle ;;
    enter) _cli_agent_send ;;
  esac
  # A key press changed the prompt: erase the prompt being left, straight to
  # the tty and once, so the new one replaces it in place (A1 findings).
  if (( _cli_agent_redraw )); then
    _cli_agent_redraw=0
    _cli_agent_prompt_rows "$_cli_agent_ps1_set"
    (( REPLY > 0 )) && { printf '\e[%dA\r\e[J' "$REPLY" >/dev/tty; } 2>/dev/null
  fi
  _cli_agent_flush_msgs
  return $st
}

# _cli_agent_prompt runs last, after the user's entries: PS1 for the prompt
# about to be drawn, with the marker when agent mode is on. A theme that sets
# PS1 at each prompt (starship and the like) keeps its PS1 as the base.
_cli_agent_prompt() {
  local st=$?
  local base=$PS1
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
  return $st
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
    (( have_first )) || s="_cli_agent_precmd${s:+; $s}"
    (( have_last )) || s="${s:+$s; }_cli_agent_prompt"
    PROMPT_COMMAND=$s
  fi
  return 0
}

_cli_agent_bind_toggle
_cli_agent_bind_enter
_cli_agent_install_precmd
