# cli-agent zsh integration: chat with an AI coding agent at your prompt.
#
#   Ctrl+Space   toggle agent mode (marker "✦ <backend> [<mode>] ❯ ")
#   Shift+Tab    agent mode: next permission mode      (off: unchanged)
#   Alt+A        agent mode: next installed backend    (off: unchanged)
#   Up / Down    agent mode: agent-mode history        (off: unchanged)
#   Ctrl+J       agent mode: insert a newline          (off: unchanged)
#   Alt+Enter    agent mode: insert a newline          (off: unchanged)
#   Enter        agent mode: send the line to the AI (so do the other keys
#                that run a line, e.g. Ctrl+O and Alt+Shift+A in emacs mode)
#
# While a reply streams, Ctrl+Space sends the turn to the background (a shell
# prompt; the agent keeps working); Ctrl+Space again shows what was missed.
# `exit` / Ctrl+D then warn once before stopping the turn.
#
# In agent mode: /new, /resume [N], /exit, /agent [name], /mode [name], /help, !cmd runs cmd.
#
# Settings, read when this file is sourced (shell key notation):
#   CLI_AGENT_KEY_TOGGLE   default '^@'   (Ctrl+Space)
#   CLI_AGENT_KEY_MODE     default '^[[Z' (Shift+Tab)
#   CLI_AGENT_KEY_BACKEND  default '^[a'  (Alt+A)
# Exported for `cli-agent doctor` and the key-conflict scan: CLI_AGENT_KEYS,
# the effective bindings ("toggle=... mode=... backend=... newline=...").
# Read at use:
#   CLI_AGENT_COLOR        marker colour, default 208
#   CLI_AGENT_BIN          path of the cli-agent binary
#
# Load it before zsh-syntax-highlighting so that plugin can wrap these widgets.
#
# Sourcing spawns no process: the binary is called only when agent mode is
# first turned on (backends, modes), to pre-warm the backend in the background
# (`cli-agent warm` on toggle, on backend switch and after /new;
# CLI_AGENT_NO_WARM=1 disables it), and when a line is sent. Sourcing it again
# (`source ~/.zshrc`) keeps the current state, agent mode included.
#
# Function bodies avoid option-dependent syntax (they are parsed with the
# user's options) and start with `emulate -L zsh` where they run code.

typeset -g _cli_agent_root=${${${(%):-%x}:-$0}:A:h:h}

# The plugin/binary protocol number, read by `cli-agent doctor`. Keep it equal
# to doctor.PluginProtocol (a Go test checks that). A plain export: no process.
export CLI_AGENT_PLUGIN_VERSION=1

# ---- state --------------------------------------------------------------------

# Every variable is created only if missing, so re-sourcing keeps the state.
() {
  emulate -L zsh
  (( ${+_cli_agent_on} ))       || typeset -gi _cli_agent_on=0
  (( ${+_cli_agent_loaded} ))   || typeset -gi _cli_agent_loaded=0
  (( ${+_cli_agent_backend} ))  || typeset -g  _cli_agent_backend=""
  (( ${+_cli_agent_mode} ))     || typeset -g  _cli_agent_mode=""
  (( ${+_cli_agent_default} ))  || typeset -g  _cli_agent_default=""
  (( ${+_cli_agent_backends} )) || typeset -ga _cli_agent_backends=()   # installed
  (( ${+_cli_agent_known} ))    || typeset -ga _cli_agent_known=()      # all
  (( ${+_cli_agent_modes} ))    || typeset -gA _cli_agent_modes=()      # backend -> "m1 m2 ..."
  # last command (preexec/precmd)
  (( ${+_cli_agent_last_cmd} ))  || typeset -g  _cli_agent_last_cmd=""
  (( ${+_cli_agent_last_exit} )) || typeset -g  _cli_agent_last_exit=""
  (( ${+_cli_agent_pending} ))   || typeset -gi _cli_agent_pending=0
  (( ${+_cli_agent_ran} ))       || typeset -gi _cli_agent_ran=0
  # set by precmd, cleared by the first line-init/redraw/widget of the new line
  (( ${+_cli_agent_fresh} ))     || typeset -gi _cli_agent_fresh=0
  # agent-mode history
  (( ${+_cli_agent_hist} ))       || typeset -ga _cli_agent_hist=()
  (( ${+_cli_agent_hist_idx} ))   || typeset -gi _cli_agent_hist_idx=1
  (( ${+_cli_agent_hist_draft} )) || typeset -g  _cli_agent_hist_draft=""
  # keys bound only while agent mode is on: saved `bindkey -L` lines to restore
  (( ${+_cli_agent_saved_keys} ))  || typeset -ga _cli_agent_saved_keys=()
  (( ${+_cli_agent_key_mode} ))    || typeset -g  _cli_agent_key_mode=${CLI_AGENT_KEY_MODE:-'^[[Z'}
  (( ${+_cli_agent_key_backend} )) || typeset -g  _cli_agent_key_backend=${CLI_AGENT_KEY_BACKEND:-'^[a'}
  # region_highlight memo needs zsh >= 5.9
  if (( ! ${+_cli_agent_memo} )); then
    local -a v=("${(@s:.:)ZSH_VERSION}")
    typeset -gi _cli_agent_memo=$(( v[1] > 5 || (v[1] == 5 && v[2] >= 9) ))
  fi
  (( ${+_cli_agent_hl} )) || typeset -g _cli_agent_hl=""
  # background turn (ADR 0006): the tab's state is "" (idle), watching,
  # background or ready; the turn folder is "" until asked for, "-" when the
  # binary has no `attach`; exit_warned: `exit` already warned once.
  (( ${+_cli_agent_bgstate} ))      || typeset -g  _cli_agent_bgstate=""
  (( ${+_cli_agent_turn_dir} ))     || typeset -g  _cli_agent_turn_dir=""
  (( ${+_cli_agent_exit_warned} ))  || typeset -gi _cli_agent_exit_warned=0
  (( ${+_cli_agent_eof_orig} ))     || typeset -gA _cli_agent_eof_orig=()   # keymap -> widget of ^D
  (( ${+_cli_agent_newline} ))      || typeset -gi _cli_agent_newline=0     # end the line after a detach
  (( ${+_cli_agent_turn_parent} ))  || typeset -gi _cli_agent_turn_parent=0 # ask takes --parent/--tty
  # the status line (see "the status line under the input"): the last feed line,
  # our part of POSTDISPLAY and its highlight entry, the feed's fd
  (( ${+_cli_agent_sl_state} ))     || typeset -g  _cli_agent_sl_state=""
  (( ${+_cli_agent_sl_elapsed} ))   || typeset -gi _cli_agent_sl_elapsed=0
  (( ${+_cli_agent_sl_step} ))      || typeset -g  _cli_agent_sl_step=""
  (( ${+_cli_agent_sl_exit} ))      || typeset -gi _cli_agent_sl_exit=0
  (( ${+_cli_agent_sl_frame} ))     || typeset -gi _cli_agent_sl_frame=0
  (( ${+_cli_agent_sl_part} ))      || typeset -g  _cli_agent_sl_part=""
  (( ${+_cli_agent_sl_hl} ))        || typeset -g  _cli_agent_sl_hl=""
  (( ${+_cli_agent_feed_fd} ))      || typeset -gi _cli_agent_feed_fd=0
  (( ${+_cli_agent_feed_buf} ))     || typeset -g  _cli_agent_feed_buf=""
  (( ${+_cli_agent_feed_got} ))     || typeset -gi _cli_agent_feed_got=0
  (( ${+_cli_agent_feed_failed} ))  || typeset -gi _cli_agent_feed_failed=0
  (( ${+_cli_agent_last_w} ))       || typeset -g  _cli_agent_last_w=""  # the widget that ran last, at the last redraw
  (( ${+_cli_agent_msg_w} ))        || typeset -g  _cli_agent_msg_w=""   # the widget that last showed a zle -M message
}

# The effective keys, for `cli-agent doctor` and the daemon's key scan. Built
# from the variables above: no process.
export CLI_AGENT_KEYS="toggle=${CLI_AGENT_KEY_TOGGLE:-^@} mode=$_cli_agent_key_mode backend=$_cli_agent_key_backend newline=^[^M"

# ---- helpers (no zle needed) ----------------------------------------------------

# The binary: $CLI_AGENT_BIN, else the repo's bin/cli-agent (dev), else PATH.
# Callers keep REPLY local (`local REPLY`) where they can.
_cli_agent_bin() {
  if [[ -n ${CLI_AGENT_BIN-} ]]; then REPLY=$CLI_AGENT_BIN
  elif [[ -x $_cli_agent_root/bin/cli-agent ]]; then REPLY=$_cli_agent_root/bin/cli-agent
  else REPLY=cli-agent
  fi
}

_cli_agent_hist_file() { REPLY=${XDG_STATE_HOME:-$HOME/.local/state}/cli-agent/history }

# One entry per line; backslashes and newlines escaped as \\ and \n.
_cli_agent_hist_load() {
  emulate -L zsh
  local REPLY
  _cli_agent_hist_file
  _cli_agent_hist=()
  if [[ -r $REPLY ]]; then
    local -a lines=("${(@f)$(<$REPLY)}")
    _cli_agent_hist=("${(@g::)${(@)lines:#}}")
  fi
  _cli_agent_hist_idx=$(( $#_cli_agent_hist + 1 ))
  _cli_agent_hist_draft=""
}

_cli_agent_hist_add() {
  emulate -L zsh
  local msg=$1 file dir REPLY
  _cli_agent_hist+=("$msg")
  _cli_agent_hist_file; file=$REPLY; dir=${file:h}
  zmodload -F zsh/files b:zf_mkdir b:zf_chmod b:zf_mv 2>/dev/null
  if [[ ! -d $dir ]]; then
    if (( ${+builtins[zf_mkdir]} )); then zf_mkdir -p -m 700 $dir; else command mkdir -p -m 700 $dir; fi || return 0
  fi
  if [[ ! -e $file ]]; then
    : >> $file || return 0
    if (( ${+builtins[zf_chmod]} )); then zf_chmod 600 $file; else command chmod 600 $file; fi
  fi
  print -r -- "${${msg//\\/\\\\}//$'\n'/\\n}" >> $file || return 0
  local -a lines=("${(@f)$(<$file)}")
  if (( $#lines > 1000 )); then
    print -rl -- "${(@)lines[-1000,-1]}" > $file.tmp.$$ || return 0
    if (( ${+builtins[zf_chmod]} )); then zf_chmod 600 $file.tmp.$$; zf_mv -f $file.tmp.$$ $file
    else command chmod 600 $file.tmp.$$; command mv -f $file.tmp.$$ $file; fi
  fi
}

# preexec/precmd: remember the last command and its status.
_cli_agent_preexec() {
  _cli_agent_last_cmd=$1
  _cli_agent_pending=1
  # `exit` warns once while a turn runs; any other command starts over
  case $1 in
    exit|logout|exit\ *|logout\ *) ;;
    *) _cli_agent_exit_warned=0 ;;
  esac
}
_cli_agent_precmd() {
  local st=$?   # must be first: the status of the user's command
  if (( _cli_agent_pending )); then
    _cli_agent_last_exit=$st
    _cli_agent_pending=0
    _cli_agent_ran=1
  fi
  _cli_agent_fresh=1
  if [[ -n $_cli_agent_bgstate || ${#_cli_agent_eof_orig} -gt 0 ]] && (( ${+functions[_cli_agent_bg_refresh]} )); then
    _cli_agent_bg_refresh
    _cli_agent_eof_sync
  fi
  if [[ $_cli_agent_bgstate == background ]]; then _cli_agent_feed_start
  elif (( _cli_agent_feed_fd )); then _cli_agent_feed_stop
  fi
  (( ${+functions[_cli_agent_hook_check]} )) && _cli_agent_hook_check
  return $st
}

() {
  emulate -L zsh
  autoload -Uz add-zsh-hook
  add-zsh-hook preexec _cli_agent_preexec
  precmd_functions=(_cli_agent_precmd ${precmd_functions:#_cli_agent_precmd})
}

[[ -o zle ]] || return 0

# ---- backends and modes (spawned lazily) -----------------------------------------

_cli_agent_load_backends() {
  emulate -L zsh
  (( _cli_agent_loaded )) && return 0
  local bin out line REPLY
  _cli_agent_bin; bin=$REPLY
  if ! out=$("$bin" backends 2>/dev/null) || [[ -z $out ]]; then
    zle -M "cli-agent: cannot run '$bin backends' (is cli-agent installed? set CLI_AGENT_BIN)"
    return 1
  fi
  _cli_agent_backends=() _cli_agent_known=()
  for line in ${(f)out}; do
    _cli_agent_known+=(${line%%$'\t'*})
    [[ ${line#*$'\t'} == installed ]] && _cli_agent_backends+=(${line%%$'\t'*})
  done
  _cli_agent_default=$_cli_agent_known[1]
  _cli_agent_loaded=1
}

_cli_agent_load_modes() { # backend
  emulate -L zsh
  [[ -n ${_cli_agent_modes[$1]-} ]] && return 0
  local bin out REPLY
  _cli_agent_bin; bin=$REPLY
  if ! out=$("$bin" modes "$1" 2>/dev/null) || [[ -z $out ]]; then
    zle -M "cli-agent: cannot list the modes of $1"
    return 1
  fi
  _cli_agent_modes[$1]=${(j: :)${(f)out}}
}

# Switch backend; its mode starts at the backend's default (first listed).
_cli_agent_set_backend() { # backend
  emulate -L zsh
  _cli_agent_load_modes $1 || return 1
  _cli_agent_backend=$1
  _cli_agent_mode=${${=_cli_agent_modes[$1]}[1]}
  (( _cli_agent_on )) && _cli_agent_warm
  return 0
}

# Start (or refresh) the conversation's warm backend process in the background,
# so the first message doesn't pay the backend's start-up. Never blocks the
# prompt and never prints. Opt out with CLI_AGENT_NO_WARM=1.
_cli_agent_warm() {
  emulate -L zsh
  [[ -n ${CLI_AGENT_NO_WARM-} ]] && return 0
  local bin; _cli_agent_bin || return 0; bin=$REPLY
  "$bin" warm --backend $_cli_agent_backend --mode $_cli_agent_mode </dev/null >/dev/null 2>&1 &!
}

# ---- display --------------------------------------------------------------------

_cli_agent_marker() {
  emulate -L zsh
  if (( _cli_agent_memo )); then
    region_highlight=("${(@)region_highlight:#*memo=cli-agent}")
  elif [[ -n $_cli_agent_hl ]]; then
    region_highlight=("${(@)region_highlight:#${~_cli_agent_hl}}")
  fi
  _cli_agent_hl=""
  if (( _cli_agent_on )); then
    PREDISPLAY="✦ $_cli_agent_backend [$_cli_agent_mode] ❯ "
    # The region stops before the trailing space: zle extends a region whose
    # end touches the insertion point, which would colour the typed text.
    local n=$(( ${#PREDISPLAY} - 1 ))
    local hl="P0 $n fg=${CLI_AGENT_COLOR:-208},bold"
    if (( _cli_agent_memo )); then
      region_highlight+=("$hl memo=cli-agent")
    else
      region_highlight+=("$hl")
      _cli_agent_hl="P0 $n *"
    fi
  else
    PREDISPLAY=""
  fi
}

# Re-assert the marker before each redraw (other plugins may reset
# region_highlight or define their own line-init).
_cli_agent_pre_redraw() {
  emulate -L zsh
  _cli_agent_last_w=$LASTWIDGET   # (outside a widget the feed handler sees none)
  _cli_agent_fresh_line
  [[ -n $_cli_agent_bgstate || -n $_cli_agent_sl_part ]] && _cli_agent_sl_apply
  (( _cli_agent_on )) || return 0
  if [[ $PREDISPLAY != "✦ $_cli_agent_backend [$_cli_agent_mode] ❯ " ]] ||
     { (( _cli_agent_memo )) && [[ -z ${(M)region_highlight:#*memo=cli-agent} ]] }; then
    _cli_agent_marker
  fi
}

# Start of a new line: marker on, history index back to the newest entry.
# Normally run by the line-init hook; when a plugin loaded later has replaced
# zle-line-init (oh-my-zsh vi-mode does `zle -N zle-line-init`), precmd
# re-registers the hook (_cli_agent_hook_check), and as a last resort the
# flag set by precmd makes the first redraw or agent widget of the line run it.
_cli_agent_fresh_line() {
  (( _cli_agent_fresh )) || return 0
  _cli_agent_fresh=0
  (( _cli_agent_on )) || return 0
  _cli_agent_hist_idx=$(( $#_cli_agent_hist + 1 ))
  _cli_agent_hist_draft=""
  # zsh-syntax-highlighting re-sourced while muted turns itself back on
  (( ${+_cli_agent_saved_hl} && ${#ZSH_HIGHLIGHT_HIGHLIGHTERS} )) && ZSH_HIGHLIGHT_HIGHLIGHTERS=()
  _cli_agent_marker
}

_cli_agent_line_init() {
  emulate -L zsh
  _cli_agent_fresh=1
  _cli_agent_fresh_line
  [[ -n $_cli_agent_bgstate ]] && _cli_agent_sl_apply
  return 0
}

# Run before each prompt: if zle-line-init is no longer the add-zle-hook-widget
# dispatcher with our hook in it, hook in again. add-zle-hook-widget keeps the
# widget that replaced the dispatcher as the first hook, so it still runs.
_cli_agent_hook_check() {
  emulate -L zsh
  local -a hooks
  zstyle -g hooks zle-line-init widgets
  [[ ${widgets[zle-line-init]-} == user:azhw:zle-line-init &&
     -n ${(M)hooks:#*:_cli_agent_line_init} ]] && return 0
  add-zle-hook-widget -d line-init _cli_agent_line_init
  add-zle-hook-widget line-init _cli_agent_line_init
}

# English isn't shell: mute zsh-syntax-highlighting and zsh-autosuggestions.
_cli_agent_mute() {
  emulate -L zsh
  if (( ${+ZSH_HIGHLIGHT_HIGHLIGHTERS} && ! ${+_cli_agent_saved_hl} )); then
    typeset -ga _cli_agent_saved_hl=("${(@)ZSH_HIGHLIGHT_HIGHLIGHTERS}")
    ZSH_HIGHLIGHT_HIGHLIGHTERS=()
  fi
  if (( ${+widgets[autosuggest-disable]} )); then
    typeset -gi _cli_agent_as_was_off=${+_ZSH_AUTOSUGGEST_DISABLED}
    zle autosuggest-disable
  fi
}
_cli_agent_unmute() {
  emulate -L zsh
  if (( ${+_cli_agent_saved_hl} )); then
    ZSH_HIGHLIGHT_HIGHLIGHTERS=("${(@)_cli_agent_saved_hl}")
    unset _cli_agent_saved_hl
  fi
  if (( ${+widgets[autosuggest-enable]} )) && (( ! ${_cli_agent_as_was_off:-0} )); then
    zle autosuggest-enable
  fi
}

# ---- keys bound only while agent mode is on ----------------------------------------

# (keymap key widget) triples. Off, these keys keep whatever they were bound to.
# Sets reply: callers keep it local.
_cli_agent_on_keys() {
  emulate -L zsh
  local km
  reply=()
  for km in emacs viins vicmd; do
    reply+=($km $_cli_agent_key_mode cli-agent-cycle-mode
            $km $_cli_agent_key_backend cli-agent-cycle-backend
            $km '^[[A' cli-agent-history-up   $km '^[OA' cli-agent-history-up
            $km '^[[B' cli-agent-history-down $km '^[OB' cli-agent-history-down)
  done
  reply+=(emacs '^J' cli-agent-newline viins '^J' cli-agent-newline
          emacs '^[^M' cli-agent-newline viins '^[^M' cli-agent-newline
          vicmd k cli-agent-history-up vicmd j cli-agent-history-down)
}

# Save the current bindings (once: also called again when the plugin is
# re-sourced while on, after the rc file may have rebound keys), bind ours.
_cli_agent_bind_on() {
  emulate -L zsh
  local -a reply t
  local i out
  _cli_agent_on_keys
  t=("${(@)reply}")
  if (( ! $#_cli_agent_saved_keys )); then
    # one subshell for all of them
    out=$(for (( i = 1; i <= $#t; i += 3 )); do bindkey -L -M $t[i] -- $t[i+1]; done)
    _cli_agent_saved_keys=("${(@f)out}")
  fi
  for (( i = 1; i <= $#t; i += 3 )); do bindkey -M $t[i] -- $t[i+1] $t[i+2]; done
}

_cli_agent_bind_off() {
  emulate -L zsh
  local line
  for line in "${(@)_cli_agent_saved_keys}"; do
    [[ $line == bindkey\ * ]] || continue
    # A key that was unbound is removed again (an undefined-key binding would
    # still make it a prefix, e.g. delay Esc in vi insert mode).
    if [[ $line == *\ undefined-key ]]; then eval "bindkey -r ${${line#bindkey }% undefined-key}"
    else eval "$line"
    fi
  done
  _cli_agent_saved_keys=()
}

# ---- widgets --------------------------------------------------------------------

_cli_agent_turn_on() {
  emulate -L zsh
  _cli_agent_load_backends || return 1
  if [[ -z $_cli_agent_backend ]]; then
    _cli_agent_set_backend $_cli_agent_default || return 1
  fi
  _cli_agent_on=1
  _cli_agent_warm
  _cli_agent_hist_load
  _cli_agent_bind_on
  _cli_agent_mute
}

_cli_agent_turn_off() {
  emulate -L zsh
  _cli_agent_on=0
  _cli_agent_bind_off
  _cli_agent_unmute
}

# ---- background turns (spec §4.1, ADR 0006) ---------------------------------------
#
# An agent question starts `cli-agent ask --turn-dir D ...` disowned, then runs
# `cli-agent attach` in the foreground. Attach exits 10 when the toggle key
# detaches: the turn runs on, agent mode goes off, and the tab is in the
# `background` state. When the turn has ended meanwhile (status.json, read at
# each prompt: no process) it is `ready`. The toggle key then attaches again
# (it replays what was missed), and lands in agent mode when the turn is over.
# The turn folder is also exported (CLI_AGENT_TURN_DIR/_TAB) so that
# `exec zsh` in the same tab finds its turn again. Nothing here runs at
# source time.

# The tab's turn folder, from the binary, once: `cli-agent turn-dir` exists
# only where `attach` does, so this also tells whether it is supported.
_cli_agent_turn_usable() {
  emulate -L zsh
  if [[ -z $_cli_agent_turn_dir ]]; then
    local bin out REPLY
    _cli_agent_bin; bin=$REPLY
    if out=$("$bin" turn-dir --tab "$$:${TTY-}" 2>/dev/null) && [[ $out == /* ]]; then
      _cli_agent_turn_dir=${out%%$'\n'*}
      # a second line, "parent": ask takes --parent and --tty
      [[ $out == *$'\n'parent ]] && _cli_agent_turn_parent=1
    else
      _cli_agent_turn_dir=-
    fi
  fi
  [[ $_cli_agent_turn_dir != - ]]
}

# Read the turn's status.json (no process): sets _cli_agent_ts_state (""
# when there is none) and _cli_agent_ts_pid.
_cli_agent_turn_status() {
  emulate -L zsh
  typeset -g _cli_agent_ts_state="" _cli_agent_ts_pid="" _cli_agent_ts_exit=0
  local f=$_cli_agent_turn_dir/status.json json
  [[ -n $_cli_agent_turn_dir && $_cli_agent_turn_dir != - && -r $f ]] || return 1
  json=$(<$f) || return 1
  [[ $json =~ '"state" *: *"([a-z]+)"' ]] && _cli_agent_ts_state=$match[1]
  [[ $json =~ '"pid" *: *([0-9]+)' ]] && _cli_agent_ts_pid=$match[1]
  [[ $json =~ '"exit" *: *([0-9]+)' ]] && _cli_agent_ts_exit=$match[1]
  [[ -n $_cli_agent_ts_state ]]
}

# At each prompt: a background turn that has ended is ready; one whose folder
# is gone is forgotten.
_cli_agent_bg_refresh() {
  emulate -L zsh
  [[ $_cli_agent_bgstate == background ]] || return 0
  if ! _cli_agent_turn_status; then
    [[ -d $_cli_agent_turn_dir ]] || _cli_agent_bgstate=""
    return 0
  fi
  if [[ $_cli_agent_ts_state == ended ]]; then
    _cli_agent_bgstate=ready
    _cli_agent_sl_state=ended _cli_agent_sl_exit=$_cli_agent_ts_exit
  fi
  return 0
}

# Forget the turn and delete its folder (it can hold secrets from tool output).
_cli_agent_turn_clear() {
  emulate -L zsh
  local d=$_cli_agent_turn_dir
  if [[ $d == */turns/* && -e $d ]]; then
    zmodload -F zsh/files b:zf_rm 2>/dev/null
    if (( ${+builtins[zf_rm]} )); then zf_rm -rf -- $d 2>/dev/null; else command rm -rf -- $d; fi
  fi
  _cli_agent_bgstate=""
  _cli_agent_feed_stop
  _cli_agent_sl_state="" _cli_agent_sl_step="" _cli_agent_sl_elapsed=0 _cli_agent_sl_exit=0
  unset CLI_AGENT_TURN_DIR CLI_AGENT_TURN_TAB
  return 0
}

# Run attach in the foreground (the caller has done `zle -I`), with the tty
# mode saved and restored around it. [pid]: the ask just started.
# Status: attach's (10 detached, N the turn's code, 1 failed, 128+N killed).
_cli_agent_attach_turn() {
  emulate -L zsh
  local bin REPLY pid=$1 saved st key=${CLI_AGENT_KEY_TOGGLE-}
  _cli_agent_bin; bin=$REPLY
  if [[ -z $pid ]] && _cli_agent_turn_status; then pid=$_cli_agent_ts_pid; fi
  local -a args=(attach --turn-dir $_cli_agent_turn_dir)
  [[ -n $pid ]] && args+=(--pid $pid)
  _cli_agent_semantic && args+=(--semantic)
  [[ -z ${NO_COLOR-} ]] && args+=(--color on)
  # the toggle key's bytes; NUL (the default) cannot be passed: left out
  if [[ -n $key ]]; then
    key=${(g:oec:)key}
    [[ $key == $'\0' || -z $key ]] || args+=(--key $key)
  fi
  _cli_agent_bgstate=watching
  _cli_agent_feed_stop
  # (a widget's stdin is not always the terminal: name it)
  saved=$(stty -g 2>/dev/null </dev/tty)
  {
    # as in _cli_agent_run: a SIGINT must not abort the widget before clean-up
    trap ':' INT
    "$bin" "${args[@]}" </dev/tty
    st=$?
  } always {
    [[ -n $saved ]] && stty $saved 2>/dev/null </dev/tty
  }
  return $st
}

# After attach (status $1): background (0) or the turn is over (1, folder gone).
_cli_agent_turn_after() {
  emulate -L zsh
  local st=$1
  if (( st != 10 )); then
    # not a normal end: attach failed or was killed while the turn still runs
    if (( st == 1 || st >= 128 )) && _cli_agent_turn_status &&
       [[ $_cli_agent_ts_state == (running|waiting) ]] &&
       kill -0 $_cli_agent_ts_pid 2>/dev/null; then
      :
    else
      _cli_agent_turn_clear
      return 1
    fi
  fi
  _cli_agent_bgstate=background
  _cli_agent_exit_warned=0
  _cli_agent_sl_state=""
  _cli_agent_feed_start
  return 0
}

# Start the turn for a question ($_cli_agent_stdin, a local of the caller) and
# watch it. Called by _cli_agent_run after zle -I, with the line emptied.
_cli_agent_run_turn() { # ask args
  emulate -L zsh
  local bin pid REPLY
  _cli_agent_bin; bin=$REPLY
  if [[ -n $_cli_agent_bgstate ]]; then
    # an earlier turn first (spec §4.4): show it; if it goes to the
    # background again, the question goes back to the line
    _cli_agent_attach_turn
    if _cli_agent_turn_after $?; then
      BUFFER=$_cli_agent_stdin; CURSOR=$#BUFFER
      (( _cli_agent_on )) && _cli_agent_turn_off
      _cli_agent_marker
      return 0
    fi
  fi
  _cli_agent_turn_clear
  export CLI_AGENT_TURN_DIR=$_cli_agent_turn_dir CLI_AGENT_TURN_TAB=$$:${TTY-}
  # CLI_AGENT_TAB names this tab (see _cli_agent_run)
  local -x CLI_AGENT_TAB=$$:${TTY-}
  if (( _cli_agent_ran )); then
    local -x CLI_AGENT_LAST_CMD=$_cli_agent_last_cmd CLI_AGENT_LAST_EXIT=$_cli_agent_last_exit
    _cli_agent_ran=0
  fi
  local color=on
  [[ -n ${NO_COLOR-} ]] && color=off
  local -a flags=(--turn-dir $_cli_agent_turn_dir --width ${COLUMNS:-80} --color $color)
  if (( _cli_agent_turn_parent )); then
    flags+=(--parent $$)
    [[ -n ${TTY-} ]] && flags+=(--tty $TTY)
  fi
  "$bin" "$@" $flags < <(print -rn -- "$_cli_agent_stdin") >/dev/null 2>&1 &!
  pid=$!
  _cli_agent_attach_turn $pid
  if _cli_agent_turn_after $?; then
    (( _cli_agent_on )) && _cli_agent_turn_off   # going background leaves agent mode
    _cli_agent_newline=1
  fi
  _cli_agent_hist_idx=$(( $#_cli_agent_hist + 1 ))
  _cli_agent_hist_draft=""
  [[ $KEYMAP == vicmd ]] && zle -K main
  _cli_agent_marker
  return 0
}

# The toggle key with a turn in the background or ready: show it (the missed
# output, then live); the half-typed line is kept. Over: land in agent mode.
_cli_agent_toggle_attach() {
  emulate -L zsh
  local buf=$BUFFER cur=$CURSOR
  CURSOR=$#BUFFER
  # the status line must not stay on screen between the prompt and the replay
  [[ -n $_cli_agent_sl_part ]] && _cli_agent_sl_strip
  zle -I
  BUFFER=""
  _cli_agent_attach_turn
  _cli_agent_turn_after $?
  local -i after=$?
  _cli_agent_sl_apply
  if (( after == 0 )); then
    (( _cli_agent_on )) && _cli_agent_turn_off
    BUFFER=$buf; CURSOR=$cur
  else
    BUFFER=$buf; CURSOR=$cur
    (( _cli_agent_on )) || _cli_agent_turn_on
    _cli_agent_hist_idx=$(( $#_cli_agent_hist + 1 ))
    _cli_agent_hist_draft=""
  fi
  [[ $KEYMAP == vicmd ]] && zle -K main
  _cli_agent_sl_apply
  _cli_agent_marker
  return 0
}

# `exit` / Ctrl+D at an empty prompt with a turn running (spec §8): the first
# time it only warns. Status 0: hold (warned); 1: go ahead.
_cli_agent_exit_guard() {
  emulate -L zsh
  [[ $_cli_agent_bgstate == background && $ZSH_SUBSHELL == 0 && -o interactive ]] || return 1
  _cli_agent_bg_refresh
  [[ $_cli_agent_bgstate == background ]] || return 1
  (( _cli_agent_exit_warned )) && return 1
  _cli_agent_exit_warned=1
  return 0
}

exit() {
  emulate -L zsh
  if _cli_agent_exit_guard; then
    print -u2 -r -- "agent turn running; exit again to stop it"
    return 0
  fi
  builtin exit "$@"
}
logout() {
  emulate -L zsh
  if _cli_agent_exit_guard; then
    print -u2 -r -- "agent turn running; exit again to stop it"
    return 0
  fi
  builtin logout "$@"
}

# Ctrl+D: at an empty line zle ends the shell on the end-of-file key before any
# binding is looked at, unless IGNORE_EOF is set. So while a turn runs in the
# background, IGNORE_EOF is on and the key is bound to this widget: the first
# press warns, the second exits (a non-empty line: the key's old widget).
_cli_agent_eof() {
  emulate -L zsh
  if [[ -z $BUFFER ]]; then
    if _cli_agent_exit_guard; then
      zle -I
      print -r -- "agent turn running; exit again to stop it"
    else
      exit
    fi
    return 0
  fi
  local w
  if [[ -o vi ]]; then w=${_cli_agent_eof_orig[viins]:-list-choices}
  else w=${_cli_agent_eof_orig[emacs]:-delete-char-or-list}
  fi
  zle $w -- "$@"
}
# Run by precmd, before each prompt: IGNORE_EOF and the key's binding follow
# the state (background: on; otherwise the user's own again). This must not be
# a function with `emulate -L` or called from one: the option change would be
# undone when it returns. The widget above covers the rest of the line, where
# the state can change without a new prompt.
#
# zle looks at IGNORE_EOF when a line starts, not at each key: a turn that went
# to the background during this line gets a new line (see _cli_agent_accept_done).
# `up` (from widgets): only switch it on; the state can change again within a
# line, and the widget copes with that.
_cli_agent_eof_sync() {
  local km out
  if [[ $_cli_agent_bgstate == background ]]; then
    (( ${#_cli_agent_eof_orig} )) && return 0
    if [[ -o ignore_eof ]]; then _cli_agent_eof_orig[ignore_eof]=on; else _cli_agent_eof_orig[ignore_eof]=off; fi
    setopt ignore_eof
    for km in emacs viins; do
      out=$(bindkey -M $km '^D' 2>/dev/null)
      _cli_agent_eof_orig[$km]=${${(Q)${(z)out}}[2]}
      bindkey -M $km '^D' _cli_agent_eof
    done
  elif [[ $1 != up ]] && (( ${#_cli_agent_eof_orig} )); then
    [[ $_cli_agent_eof_orig[ignore_eof] == on ]] || unsetopt ignore_eof
    for km in emacs viins; do
      if [[ -n $_cli_agent_eof_orig[$km] ]]; then bindkey -M $km '^D' $_cli_agent_eof_orig[$km]
      else bindkey -r -M $km '^D'
      fi
    done
    _cli_agent_eof_orig=()
  fi
  return 0
}

# ---- the status line under the input (spec §4.2, §7.16; ADR 0006) -----------------
#
# While a turn is in the background (or ready) a dim line is drawn below the
# buffer: "⠼ agent · 0:42 · Bash: npm test", then "✓ reply ready · Ctrl+Space".
# It lives in POSTDISPLAY (not `zle -M`, which completion lists and other
# plugins use): after whatever another plugin put there (an autosuggestion),
# with a dim region_highlight entry. Only our own part is ever removed.
#
# Updates come from `cli-agent status-feed`, a hidden command that prints a line
# about every 200 ms (state, elapsed seconds, step, exit). It is started only
# while a background turn exists (not at source time), read through a zle -F
# handler, and stopped when the state leaves background, when attaching and at
# exit. When its "ended" line arrives the state becomes ready at once, at an
# idle prompt too.

# The toggle key as the user knows it: ^@ is Ctrl+Space, ^T Ctrl+T, ^[x Alt+x.
# Sets REPLY.
_cli_agent_key_label() {
  emulate -L zsh
  local k=${1-}
  case $k in
    ''|'^@'|'^ '|'\C-@'|'\C- ') REPLY="Ctrl+Space" ;;
    '^'[A-Za-z])               REPLY="Ctrl+${(U)k[2]}" ;;
    '\C-'[A-Za-z])             REPLY="Ctrl+${(U)k[4]}" ;;
    '^['[^[:cntrl:]]|'\e'[^[:cntrl:]]) REPLY="Alt+${k[3]}" ;;
    '\M-'[^[:cntrl:]])         REPLY="Alt+${k[4]}" ;;
    *)                         REPLY=$k ;;
  esac
}

# The line's text, from the last feed line: sets REPLY ("" when there is
# nothing to show yet).
_cli_agent_sl_text() {
  emulate -L zsh
  REPLY=""
  local frames='⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏' f
  f=${frames[$(( _cli_agent_sl_frame % 10 + 1 ))]}
  if [[ $_cli_agent_sl_state == ended ]]; then
    _cli_agent_key_label ${CLI_AGENT_KEY_TOGGLE-}
    if (( _cli_agent_sl_exit == 0 )); then REPLY="✓ reply ready · $REPLY"
    else REPLY="✗ agent stopped · $REPLY"
    fi
  elif [[ $_cli_agent_sl_state == waiting || $_cli_agent_sl_step == "waiting for another tab" ]]; then
    REPLY="$f agent · waiting for another tab"
  elif [[ -n $_cli_agent_sl_state ]]; then
    local -i s=_cli_agent_sl_elapsed
    REPLY="$f agent · $(( s / 60 )):${(l:2::0:)$(( s % 60 ))}"
    [[ -n $_cli_agent_sl_step ]] && REPLY+=" · $_cli_agent_sl_step"
  fi
  return 0
}

# Take our part out of POSTDISPLAY and our entry out of region_highlight.
_cli_agent_sl_strip() {
  emulate -L zsh
  local part=$_cli_agent_sl_part
  if [[ -n $part ]]; then
    if [[ $POSTDISPLAY == *"$part" ]]; then
      POSTDISPLAY=${POSTDISPLAY%"$part"}
    elif [[ $POSTDISPLAY == *"${part#$'\n'}" ]]; then
      # another plugin's "typed the next character" shortcut ate the newline
      POSTDISPLAY=${POSTDISPLAY%"${part#$'\n'}"}
    fi
  fi
  region_highlight=("${(@)region_highlight:#*memo=cli-agent-status}")
  [[ -n $_cli_agent_sl_hl ]] && region_highlight=("${(@)region_highlight:#${(b)_cli_agent_sl_hl}}")
  _cli_agent_sl_part="" _cli_agent_sl_hl=""
  return 0
}

# Before an autosuggestion is accepted (it does BUFFER+=$POSTDISPLAY) our part
# must not be in POSTDISPLAY: wrap its widgets' functions once, when ours is
# first drawn (zsh-autosuggestions loaded or not, it is looked at then).
_cli_agent_sl_guard() {
  emulate -L zsh
  local f
  for f in _zsh_autosuggest_accept _zsh_autosuggest_partial_accept _zsh_autosuggest_execute; do
    (( ${+functions[$f]} )) || continue
    [[ $functions[$f] == *_cli_agent_sl_strip* ]] && continue
    functions[_cli_agent_orig$f]=$functions[$f]
    functions[$f]="_cli_agent_sl_strip; _cli_agent_orig$f \"\$@\""
  done
  # `zle -M text` is how plugins show a message: note which widget did, so
  # that the feed leaves it on screen (unless a function zle exists already).
  if (( ! ${+functions[zle]} )); then
    functions[zle]='[[ ${1-} == -M && -n ${2-} ]] && _cli_agent_msg_w=$WIDGET; builtin zle "$@"'
  fi
}

# Make POSTDISPLAY and region_highlight show the line (or not). Idempotent;
# run before each redraw and by the feed's widget.
_cli_agent_sl_apply() {
  emulate -L zsh
  if [[ $_cli_agent_bgstate != (background|ready) ]]; then
    [[ -n $_cli_agent_sl_part ]] && _cli_agent_sl_strip
    return 0
  fi
  _cli_agent_sl_text
  local text=$REPLY
  _cli_agent_sl_strip
  [[ -n $text ]] || return 0
  _cli_agent_sl_guard
  local part=$'\n'$text
  local -i start=$(( $#BUFFER + $#POSTDISPLAY ))
  POSTDISPLAY+=$part
  _cli_agent_sl_part=$part
  _cli_agent_sl_hl="$start $(( start + $#part )) fg=8"
  if (( _cli_agent_memo )); then
    region_highlight+=("$_cli_agent_sl_hl memo=cli-agent-status")
  else
    region_highlight+=("$_cli_agent_sl_hl")
  fi
  return 0
}

# The feed's widget: the handler is not in widget context, so it cannot touch
# POSTDISPLAY itself.
_cli_agent_sl_redraw() {
  emulate -L zsh
  _cli_agent_msg_w=""
  _cli_agent_sl_apply
  zle -R
}

# Line finished: the status line must not stay in the scrollback.
_cli_agent_line_finish() {
  emulate -L zsh
  [[ -n $_cli_agent_sl_part ]] && _cli_agent_sl_strip
  return 0
}

_cli_agent_feed_start() {
  emulate -L zsh
  (( _cli_agent_feed_fd || _cli_agent_feed_failed )) && return 0
  [[ $_cli_agent_bgstate == background && -n $_cli_agent_turn_dir && $_cli_agent_turn_dir != - ]] || return 0
  local bin REPLY
  _cli_agent_bin; bin=$REPLY
  [[ -n $bin ]] || return 0
  zmodload -F zsh/system b:sysread 2>/dev/null || return 0
  local -i fd
  exec {fd}< <("$bin" status-feed --turn-dir $_cli_agent_turn_dir </dev/null 2>/dev/null) || return 0
  _cli_agent_feed_fd=$fd
  _cli_agent_feed_buf="" _cli_agent_feed_got=0
  zle -F $fd _cli_agent_feed_handler
  return 0
}

_cli_agent_feed_stop() {
  emulate -L zsh
  local -i fd=_cli_agent_feed_fd
  (( fd )) || return 0
  _cli_agent_feed_fd=0 _cli_agent_feed_buf=""
  zle -F -d $fd 2>/dev/null
  exec {fd}<&-
  return 0
}

# zle -F handler: read what the feed has printed, keep the last line, redraw.
_cli_agent_feed_handler() {
  emulate -L zsh
  local -i fd=$1 rc eof=0 changed=0
  local chunk
  [[ $fd == $_cli_agent_feed_fd ]] || { zle -F -d $fd 2>/dev/null; return 0 }
  [[ -n ${2-} ]] && eof=1   # hup, err
  while :; do
    sysread -i $fd -t 0 chunk 2>/dev/null; rc=$?
    if (( rc == 0 )); then _cli_agent_feed_buf+=$chunk
    elif (( rc == 5 )); then eof=1; break
    else break
    fi
  done
  if [[ $_cli_agent_feed_buf == *$'\n'* ]]; then
    local complete=${_cli_agent_feed_buf%$'\n'*}
    _cli_agent_feed_buf=${_cli_agent_feed_buf##*$'\n'}
    local -a f=("${(@ps:\t:)${complete##*$'\n'}}")
    _cli_agent_sl_state=$f[1]
    _cli_agent_sl_elapsed=${f[2]:-0}
    _cli_agent_sl_step=$f[3]
    _cli_agent_sl_exit=${f[4]:-0}
    (( _cli_agent_sl_frame++ ))
    _cli_agent_feed_got=1
    changed=1
    if [[ $f[1] == ended ]]; then
      [[ $_cli_agent_bgstate == background ]] && _cli_agent_bgstate=ready
      eof=1
    fi
  fi
  if (( eof )); then
    # no line at all: a binary without the command; do not start it again
    (( _cli_agent_feed_got )) || _cli_agent_feed_failed=1
    _cli_agent_feed_stop
  fi
  (( changed )) || return 0
  # A completion listing or another plugin's `zle -M` message is on screen
  # when the last widget that ran made one: it wins (a redraw would wipe
  # it); the line comes back with the next key.
  local lw=$_cli_agent_last_w
  [[ -n $lw && $lw == $_cli_agent_msg_w ]] && return 0
  [[ $lw == *(complet|list|menu|expand|correct|approximate)* ]] && return 0
  zle _cli_agent_sl_redraw 2>/dev/null
  return 0
}

# The shell is going away (not `exec`): stop the turn, drop its output. The
# turn also stops by itself when its parent is gone (core).
_cli_agent_zshexit() {
  emulate -L zsh
  _cli_agent_feed_stop
  [[ -n $_cli_agent_bgstate ]] || return 0
  if _cli_agent_turn_status && [[ $_cli_agent_ts_state != ended && -n $_cli_agent_ts_pid ]]; then
    local pid=$_cli_agent_ts_pid i
    kill -TERM $pid 2>/dev/null
    # let it stop (up to 1 s): it writes into the folder until then
    zmodload -F zsh/zselect b:zselect 2>/dev/null
    for (( i = 0; i < 20; i++ )); do
      kill -0 $pid 2>/dev/null || break
      zselect -t 5
    done
  fi
  _cli_agent_turn_clear
}

# (the widget itself has no `emulate -L`, so that _cli_agent_eof_sync's option
# change outlives it)
cli-agent-toggle() {
  _cli_agent_toggle
  _cli_agent_eof_sync up
  return 0
}

_cli_agent_toggle() {
  emulate -L zsh
  if [[ $_cli_agent_bgstate == (background|ready) ]]; then
    _cli_agent_toggle_attach
    return 0
  fi
  if (( _cli_agent_on )); then _cli_agent_turn_off
  else _cli_agent_turn_on || return 0
  fi
  _cli_agent_marker
  (( _cli_agent_on )) && _cli_agent_keys_notice
  return 0
}

# Key conflicts (the daemon's daily scan writes keymap.sig, a signature of the
# conflict set; "none" when there are none). On toggle-on, if it differs from
# the last one we mentioned (keymap.warned), say so once and remember it. Only
# zsh builtins: no process, and no scan here.
_cli_agent_keys_notice() {
  emulate -L zsh
  local dir sig warned
  if [[ $XDG_STATE_HOME == /* ]]; then dir=$XDG_STATE_HOME; else dir=$HOME/.local/state; fi
  dir=$dir/cli-agent
  [[ -r $dir/keymap.sig ]] || return 0
  read -r sig < $dir/keymap.sig 2>/dev/null
  [[ -n $sig ]] || return 0
  [[ -r $dir/keymap.warned ]] && read -r warned < $dir/keymap.warned 2>/dev/null
  [[ $sig == $warned ]] && return 0
  print -r -- $sig > $dir/keymap.warned 2>/dev/null
  [[ $sig == none ]] && return 0
  zle -M "cli-agent: a key is taken by your terminal or the system. Run: cli-agent doctor"
}

cli-agent-cycle-mode() {
  emulate -L zsh
  (( _cli_agent_on )) || return 0
  local -a m=(${=_cli_agent_modes[$_cli_agent_backend]})
  (( $#m )) || return 0
  _cli_agent_mode=$m[$(( ${m[(Ie)$_cli_agent_mode]} % $#m + 1 ))]
  _cli_agent_marker
}

cli-agent-cycle-backend() {
  emulate -L zsh
  (( _cli_agent_on )) || return 0
  local -a b=("${(@)_cli_agent_backends}")
  if (( $#b == 0 )) || [[ $#b == 1 && $b[1] == $_cli_agent_backend ]]; then
    zle -M "only $_cli_agent_backend installed"
    return 0
  fi
  _cli_agent_set_backend $b[$(( ${b[(Ie)$_cli_agent_backend]} % $#b + 1 ))] || return 0
  _cli_agent_marker
}

cli-agent-history-up() {
  emulate -L zsh
  _cli_agent_fresh_line
  (( _cli_agent_on )) || return 0
  if [[ $LBUFFER == *$'\n'* ]]; then zle .up-line; return; fi
  (( _cli_agent_hist_idx > 1 )) || return 0
  (( _cli_agent_hist_idx > $#_cli_agent_hist )) && _cli_agent_hist_draft=$BUFFER
  (( _cli_agent_hist_idx-- ))
  BUFFER=$_cli_agent_hist[_cli_agent_hist_idx]
  CURSOR=$#BUFFER
}

cli-agent-history-down() {
  emulate -L zsh
  _cli_agent_fresh_line
  (( _cli_agent_on )) || return 0
  if [[ $RBUFFER == *$'\n'* ]]; then zle .down-line; return; fi
  (( _cli_agent_hist_idx <= $#_cli_agent_hist )) || return 0
  (( _cli_agent_hist_idx++ ))
  if (( _cli_agent_hist_idx > $#_cli_agent_hist )); then BUFFER=$_cli_agent_hist_draft
  else BUFFER=$_cli_agent_hist[_cli_agent_hist_idx]
  fi
  CURSOR=$#BUFFER
}

cli-agent-newline() {
  (( _cli_agent_on )) || return 0
  LBUFFER+=$'\n'
}

# _cli_agent_semantic: is a terminal integration marking prompts with OSC 133
# (Ghostty, kitty, WezTerm, VS Code, iTerm2)? Those terminals erase the prompt
# on resize, expecting zsh to redraw it. A reply runs inside zle, where preexec
# never runs, so we mark it as command output ourselves; otherwise a resize
# (e.g. switching tabs) wipes the reply. Checked at run time: integrations may
# load after the plugin.
_cli_agent_semantic() {
  (( ${+_ghostty_state} || ${+functions[_ksi_precmd]} || ${+functions[__vsc_precmd]} ||
     ${+functions[iterm2_precmd]} || ${+functions[__wezterm_semantic_precmd]} ))
}

# Run `cli-agent <args>` below the typed line, then give back a fresh,
# empty agent-mode line. Input for `ask` comes from $_cli_agent_stdin, a local
# of the caller (_cli_agent_accept).
_cli_agent_run() {
  emulate -L zsh   # includes local_traps: the INT trap below ends with us
  local bin REPLY
  _cli_agent_bin; bin=$REPLY
  CURSOR=$#BUFFER
  [[ -n $_cli_agent_sl_part ]] && _cli_agent_sl_strip
  zle -I   # leave the line on screen, move below it, restore the tty modes
  # Empty the line now (zle -I has drawn it): if the command is stopped
  # (Ctrl+Z), zsh leaves the widget early and would run the line (spec §4).
  BUFFER=""
  # An agent question runs as a background-capable turn (Ctrl+Space detaches);
  # without `attach` in the binary it stays in the foreground, below.
  if [[ $1 == ask ]] && _cli_agent_turn_usable; then
    _cli_agent_run_turn "$@"
    return 0
  fi
  local semantic=0 st
  if _cli_agent_semantic; then semantic=1; print -n -- $'\e]133;C\a'; fi
  {
    # Ctrl+C reaches cli-agent (it stops the backend and exits 130). The trap
    # keeps zsh from aborting the widget on SIGINT, so the clean-up below
    # still runs, even if cli-agent dies of the SIGINT instead of handling it.
    trap ':' INT
    # CLI_AGENT_TAB names this tab (shell pid and tty): the main session
    # records each tab's environment and runs a turn's commands with the
    # sending tab's (spec §12 6a). Only parameter expansion: no process.
    if (( _cli_agent_ran )) && [[ $1 == ask ]]; then
      print -rn -- "$_cli_agent_stdin" |
        CLI_AGENT_TAB=$$:${TTY-} CLI_AGENT_LAST_CMD=$_cli_agent_last_cmd CLI_AGENT_LAST_EXIT=$_cli_agent_last_exit "$bin" "$@"
      _cli_agent_ran=0
    elif [[ $1 == ask ]]; then
      print -rn -- "$_cli_agent_stdin" | CLI_AGENT_TAB=$$:${TTY-} "$bin" "$@"
    else
      "$bin" "$@" </dev/null
    fi
  }
  st=$?
  (( semantic )) && print -n -- $'\e]133;D;'$st$'\a'
  _cli_agent_hist_idx=$(( $#_cli_agent_hist + 1 ))
  _cli_agent_hist_draft=""
  # A new line starts in the main keymap (vi insert mode), as after accept-line.
  [[ $KEYMAP == vicmd ]] && zle -K main
  _cli_agent_marker
}

_cli_agent_help() {
  zle -M "cli-agent: agent mode — Enter sends the line to $_cli_agent_backend
  Ctrl+Space  leave agent mode        Shift+Tab  next mode
  Alt+A       next backend            Up/Down    agent history
  /new         new conversation       /exit      leave agent mode
  /resume      list conversations     /resume N  switch to number N
  /agent NAME  switch backend         /mode NAME switch mode
  !cmd         run cmd in the shell   /help      this help"
}

_cli_agent_slash_agent() { # name
  emulate -L zsh
  if [[ -z $1 ]]; then
    zle -M "backends: ${_cli_agent_backends[*]} (current: $_cli_agent_backend)"
  elif (( ${_cli_agent_backends[(Ie)$1]} )); then
    _cli_agent_set_backend $1
  elif (( ${_cli_agent_known[(Ie)$1]} )); then
    zle -M "cli-agent: $1 is not installed (see: cli-agent backends)"
  else
    zle -M "cli-agent: unknown backend: $1"
  fi
}

_cli_agent_slash_mode() { # name
  emulate -L zsh
  local -a m=(${=_cli_agent_modes[$_cli_agent_backend]})
  if [[ -z $1 ]]; then
    zle -M "modes: ${m[*]} (current: $_cli_agent_mode)"
  elif (( ${m[(Ie)$1]} )); then
    _cli_agent_mode=$1
  else
    zle -M "cli-agent: unknown mode for $_cli_agent_backend: $1 (modes: ${m[*]})"
  fi
}

# Every accept widget: on, the line goes to the agent; off, the widget's
# previous definition runs.
_cli_agent_accept() { # orig-widget [args]
  local orig=$1; shift
  if (( ! _cli_agent_on )); then
    zle $orig -- "$@"
    return
  fi
  emulate -L zsh -o extended_glob
  local msg=$BUFFER
  local line=${${msg##[[:space:]]#}%%[[:space:]]#}
  if [[ -z $line ]]; then BUFFER=""; return 0; fi
  _cli_agent_hist_add "$msg"
  local arg=${${line##/[a-z]##}##[[:space:]]#}
  case $line in
    /new)  _cli_agent_run reset --backend $_cli_agent_backend; _cli_agent_warm ;;
    /resume) _cli_agent_run resume --backend $_cli_agent_backend ;;
    /resume[[:space:]]*) _cli_agent_run resume --backend $_cli_agent_backend "$arg"; _cli_agent_warm ;;
    /exit) BUFFER=""; _cli_agent_turn_off; _cli_agent_marker ;;
    /help) BUFFER=""; _cli_agent_help ;;
    /agent|/agent[[:space:]]*) BUFFER=""; _cli_agent_slash_agent "$arg"; _cli_agent_marker ;;
    /mode|/mode[[:space:]]*)   BUFFER=""; _cli_agent_slash_mode "$arg"; _cli_agent_marker ;;
    \!*)
      # An explicit escape: run the rest as a shell command, stay in agent mode.
      BUFFER=${line#\!}
      zle _cli_agent_orig_accept_line ;;
    *)
      local _cli_agent_stdin=$msg   # read by _cli_agent_run (dynamic scope)
      _cli_agent_run ask --stdin --backend $_cli_agent_backend --mode $_cli_agent_mode ;;
  esac
}
# After an accept widget: IGNORE_EOF for a running turn, and when the question
# just went to the background, end this line (empty) so the next one starts
# with it (no `emulate -L`, see _cli_agent_eof_sync).
_cli_agent_accept_done() {
  _cli_agent_eof_sync up
  if (( _cli_agent_newline )); then
    _cli_agent_newline=0
    zle -I   # nothing to redraw: the line is empty and the reply is above it
    zle .accept-line
  fi
  return 0
}
_cli_agent_accept_line()                   { _cli_agent_accept _cli_agent_orig_accept_line "$@"; local st=$?; _cli_agent_accept_done; return $st }
_cli_agent_accept_and_hold()               { _cli_agent_accept _cli_agent_orig_accept_and_hold "$@"; local st=$?; _cli_agent_accept_done; return $st }
_cli_agent_accept_line_and_down_history()  { _cli_agent_accept _cli_agent_orig_accept_line_and_down_history "$@"; local st=$?; _cli_agent_accept_done; return $st }
_cli_agent_accept_and_infer_next_history() { _cli_agent_accept _cli_agent_orig_accept_and_infer_next_history "$@"; local st=$?; _cli_agent_accept_done; return $st }

# ---- registration ---------------------------------------------------------------

() {
  emulate -L zsh
  local w km
  for w in cli-agent-toggle cli-agent-cycle-mode cli-agent-cycle-backend \
           cli-agent-history-up cli-agent-history-down cli-agent-newline; do
    zle -N $w
  done
  # Take over the widgets that run the line (so every key bound to them
  # works), keeping the previous definitions for when agent mode is off.
  # (accept-search only leaves incremental search: not taken over.) Done once:
  # when re-sourced, other plugins may have wrapped ours, and wrapping again
  # would make the off path call itself.
  local u
  for w in accept-line accept-and-hold accept-line-and-down-history \
           accept-and-infer-next-history; do
    u=${w//-/_}
    (( ${+widgets[_cli_agent_orig_$u]} )) && continue
    zle -A $w _cli_agent_orig_$u
    zle -N $w _cli_agent_$u
  done
  zle -N _cli_agent_eof
  zle -N _cli_agent_sl_redraw
  add-zsh-hook zshexit _cli_agent_zshexit
  autoload -Uz add-zle-hook-widget
  add-zle-hook-widget line-init _cli_agent_line_init
  add-zle-hook-widget line-pre-redraw _cli_agent_pre_redraw
  add-zle-hook-widget line-finish _cli_agent_line_finish
  for km in emacs viins vicmd; do
    bindkey -M $km -- ${CLI_AGENT_KEY_TOGGLE:-'^@'} cli-agent-toggle
  done
  # Re-sourced while on: the rc file may have rebound our keys.
  (( _cli_agent_on )) && _cli_agent_bind_on
  return 0
}

# After `exec zsh` in the same tab (same pid and tty), or a re-source that lost
# the state: the turn folder exported by the old shell is picked up again, as
# background (ready once it has ended). Only builtins: no process.
() {
  emulate -L zsh
  [[ -z $_cli_agent_bgstate && -n ${CLI_AGENT_TURN_DIR-} &&
     ${CLI_AGENT_TURN_TAB-} == "$$:${TTY-}" && -r $CLI_AGENT_TURN_DIR/status.json ]] || return 0
  _cli_agent_turn_dir=$CLI_AGENT_TURN_DIR
  _cli_agent_bgstate=background
  _cli_agent_bg_refresh
  return 0
}
