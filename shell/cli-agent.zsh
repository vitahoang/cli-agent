# cli-agent zsh integration: chat with an AI coding agent at your prompt.
#
#   Ctrl+Space   toggle agent mode (marker "✦ <backend> [<mode>] ❯ ")
#   Shift+Tab    agent mode: next permission mode      (off: unchanged)
#   Alt+A        agent mode: next installed backend    (off: unchanged)
#   Up / Down    agent mode: agent-mode history        (off: unchanged)
#   Ctrl+J       agent mode: insert a newline          (off: unchanged)
#   Enter        agent mode: send the line to the AI
#
# In agent mode: /new, /exit, /agent [name], /mode [name], /help, !cmd runs cmd.
#
# Settings, read when this file is sourced (shell key notation):
#   CLI_AGENT_KEY_TOGGLE   default '^@'   (Ctrl+Space)
#   CLI_AGENT_KEY_MODE     default '^[[Z' (Shift+Tab)
#   CLI_AGENT_KEY_BACKEND  default '^[a'  (Alt+A)
# Read at use:
#   CLI_AGENT_COLOR        marker colour, default 208
#   CLI_AGENT_BIN          path of the cli-agent binary
#
# Load it before zsh-syntax-highlighting so that plugin can wrap these widgets.
#
# Sourcing spawns no process: the binary is called only when agent mode is
# first turned on (backends, modes) and when a line is sent.

typeset -g _cli_agent_root=${${${(%):-%x}:-$0}:A:h:h}

# ---- state --------------------------------------------------------------------

typeset -gi _cli_agent_on=0 _cli_agent_loaded=0
typeset -g  _cli_agent_backend="" _cli_agent_mode="" _cli_agent_default=""
typeset -ga _cli_agent_backends=() _cli_agent_known=()   # installed / all
typeset -gA _cli_agent_modes=()                          # backend -> "m1 m2 ..."
# last command (preexec/precmd)
typeset -g  _cli_agent_last_cmd="" _cli_agent_last_exit=""
typeset -gi _cli_agent_pending=0 _cli_agent_ran=0
# agent-mode history
typeset -ga _cli_agent_hist=()
typeset -gi _cli_agent_hist_idx=1
typeset -g  _cli_agent_hist_draft=""
# keys bound only while agent mode is on: saved `bindkey -L` lines to restore
typeset -ga _cli_agent_saved_keys=()
typeset -g  _cli_agent_key_mode=${CLI_AGENT_KEY_MODE:-'^[[Z'}
typeset -g  _cli_agent_key_backend=${CLI_AGENT_KEY_BACKEND:-'^[a'}
# region_highlight memo needs zsh >= 5.9
typeset -gi _cli_agent_memo=0
[[ $ZSH_VERSION == (5.<9->|<6->)* ]] && _cli_agent_memo=1
typeset -g  _cli_agent_hl=""

# ---- helpers (no zle needed) ----------------------------------------------------

# The binary: $CLI_AGENT_BIN, else the repo's bin/cli-agent (dev), else PATH.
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
  local msg=$1 file dir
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
}
_cli_agent_precmd() {
  local st=$?   # must be first: the status of the user's command
  if (( _cli_agent_pending )); then
    _cli_agent_last_exit=$st
    _cli_agent_pending=0
    _cli_agent_ran=1
  fi
  return $st
}

autoload -Uz add-zsh-hook
add-zsh-hook preexec _cli_agent_preexec
precmd_functions=(_cli_agent_precmd ${precmd_functions:#_cli_agent_precmd})

[[ -o zle ]] || return 0

# ---- backends and modes (spawned lazily) -----------------------------------------

_cli_agent_load_backends() {
  emulate -L zsh
  (( _cli_agent_loaded )) && return 0
  local bin out line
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
  local bin out
  _cli_agent_bin; bin=$REPLY
  if ! out=$("$bin" modes "$1" 2>/dev/null) || [[ -z $out ]]; then
    zle -M "cli-agent: cannot list the modes of $1"
    return 1
  fi
  _cli_agent_modes[$1]=${(j: :)${(f)out}}
}

# Switch backend; its mode starts at the backend's default (first listed).
_cli_agent_set_backend() { # backend
  _cli_agent_load_modes $1 || return 1
  _cli_agent_backend=$1
  _cli_agent_mode=${${=_cli_agent_modes[$1]}[1]}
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
  (( _cli_agent_on )) || return 0
  if [[ $PREDISPLAY != "✦ $_cli_agent_backend [$_cli_agent_mode] ❯ " ]] ||
     { (( _cli_agent_memo )) && [[ -z ${(M)region_highlight:#*memo=cli-agent} ]] }; then
    _cli_agent_marker
  fi
}

_cli_agent_line_init() {
  (( _cli_agent_on )) || return 0
  _cli_agent_hist_idx=$(( $#_cli_agent_hist + 1 ))
  _cli_agent_hist_draft=""
  _cli_agent_marker
}

# English isn't shell: mute zsh-syntax-highlighting and zsh-autosuggestions.
_cli_agent_mute() {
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
_cli_agent_on_keys() {
  local km
  reply=()
  for km in emacs viins vicmd; do
    reply+=($km $_cli_agent_key_mode cli-agent-cycle-mode
            $km $_cli_agent_key_backend cli-agent-cycle-backend
            $km '^[[A' cli-agent-history-up   $km '^[OA' cli-agent-history-up
            $km '^[[B' cli-agent-history-down $km '^[OB' cli-agent-history-down)
  done
  reply+=(emacs '^J' cli-agent-newline viins '^J' cli-agent-newline
          vicmd k cli-agent-history-up vicmd j cli-agent-history-down)
}

_cli_agent_bind_on() {
  emulate -L zsh
  (( $#_cli_agent_saved_keys )) && return 0
  _cli_agent_on_keys
  local -a t=("${(@)reply}")
  local i out
  # Save the current bindings (one subshell for all of them), then bind ours.
  out=$(for (( i = 1; i <= $#t; i += 3 )); do bindkey -L -M $t[i] -- $t[i+1]; done)
  _cli_agent_saved_keys=("${(@f)out}")
  for (( i = 1; i <= $#t; i += 3 )); do bindkey -M $t[i] -- $t[i+1] $t[i+2]; done
}

_cli_agent_bind_off() {
  emulate -L zsh
  local line
  for line in "${(@)_cli_agent_saved_keys}"; do
    [[ $line == bindkey\ * ]] && eval "$line"
  done
  _cli_agent_saved_keys=()
}

# ---- widgets --------------------------------------------------------------------

_cli_agent_turn_on() {
  _cli_agent_load_backends || return 1
  if [[ -z $_cli_agent_backend ]]; then
    _cli_agent_set_backend $_cli_agent_default || return 1
  fi
  _cli_agent_on=1
  _cli_agent_hist_load
  _cli_agent_bind_on
  _cli_agent_mute
}

_cli_agent_turn_off() {
  _cli_agent_on=0
  _cli_agent_bind_off
  _cli_agent_unmute
}

cli-agent-toggle() {
  emulate -L zsh
  if (( _cli_agent_on )); then _cli_agent_turn_off
  else _cli_agent_turn_on || return 0
  fi
  _cli_agent_marker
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

# Run `cli-agent <args>` below the typed line, then give back a fresh,
# empty agent-mode line. Input for the command comes from $_cli_agent_stdin.
_cli_agent_run() {
  local bin
  _cli_agent_bin; bin=$REPLY
  CURSOR=$#BUFFER
  zle -I   # leave the line on screen, move below it, restore the tty modes
  {
    # Ctrl+C reaches cli-agent (it stops the backend and exits 130). A trap
    # keeps zsh from aborting the widget before cli-agent has finished.
    setopt local_traps
    trap ':' INT
    if (( _cli_agent_ran )) && [[ $1 == ask ]]; then
      print -rn -- "$_cli_agent_stdin" |
        CLI_AGENT_LAST_CMD=$_cli_agent_last_cmd CLI_AGENT_LAST_EXIT=$_cli_agent_last_exit "$bin" "$@"
      _cli_agent_ran=0
    elif [[ $1 == ask ]]; then
      print -rn -- "$_cli_agent_stdin" | "$bin" "$@"
    else
      "$bin" "$@" </dev/null
    fi
  }
  BUFFER=""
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

_cli_agent_accept_line() {
  if (( ! _cli_agent_on )); then
    zle _cli_agent_orig_accept_line -- "$@"
    return
  fi
  emulate -L zsh -o extended_glob
  local msg=$BUFFER
  local line=${${msg##[[:space:]]#}%%[[:space:]]#}
  if [[ -z $line ]]; then BUFFER=""; return 0; fi
  _cli_agent_hist_add "$msg"
  local arg=${${line##/[a-z]##}##[[:space:]]#}
  case $line in
    /new)  _cli_agent_run reset --backend $_cli_agent_backend ;;
    /exit) BUFFER=""; _cli_agent_turn_off; _cli_agent_marker ;;
    /help) BUFFER=""; _cli_agent_help ;;
    /agent|/agent[[:space:]]*) BUFFER=""; _cli_agent_slash_agent "$arg"; _cli_agent_marker ;;
    /mode|/mode[[:space:]]*)   BUFFER=""; _cli_agent_slash_mode "$arg"; _cli_agent_marker ;;
    \!*)
      # An explicit escape: run the rest as a shell command, stay in agent mode.
      BUFFER=${line#\!}
      zle _cli_agent_orig_accept_line ;;
    *)
      typeset -g _cli_agent_stdin=$msg
      _cli_agent_run ask --stdin --backend $_cli_agent_backend --mode $_cli_agent_mode
      unset _cli_agent_stdin ;;
  esac
}

# ---- registration ---------------------------------------------------------------

() {
  emulate -L zsh
  local w km
  for w in cli-agent-toggle cli-agent-cycle-mode cli-agent-cycle-backend \
           cli-agent-history-up cli-agent-history-down cli-agent-newline; do
    zle -N $w
  done
  # Take over accept-line (so every key bound to it works), keeping the
  # previous definition for when agent mode is off.
  if [[ ${widgets[accept-line]-} != user:_cli_agent_accept_line ]]; then
    zle -A accept-line _cli_agent_orig_accept_line
    zle -N accept-line _cli_agent_accept_line
  fi
  autoload -Uz add-zle-hook-widget
  add-zle-hook-widget line-init _cli_agent_line_init
  add-zle-hook-widget line-pre-redraw _cli_agent_pre_redraw
  for km in emacs viins vicmd; do
    bindkey -M $km -- ${CLI_AGENT_KEY_TOGGLE:-'^@'} cli-agent-toggle
  done
}
