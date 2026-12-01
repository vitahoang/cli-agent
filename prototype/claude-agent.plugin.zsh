# claude-agent — chat with Claude Code right at your zsh prompt.
#
#   Ctrl+Space   toggle agent mode (Enter sends the line to Claude instead of running it)
#   Shift+Tab    in agent mode, cycle permission mode: manual → acceptEdits → plan → auto
#   /new         start a fresh conversation for this folder
#   /exit        leave agent mode
#
# Settings (set before oh-my-zsh loads, e.g. in ~/.zshrc):
#   CLAUDE_AGENT_MODE        starting permission mode   (default: manual)
#   CLAUDE_AGENT_TOGGLE_KEY  key sequence for toggling  (default: '^@' = Ctrl+Space)
#   CLAUDE_AGENT_COLOR       marker colour              (default: 208, orange)

typeset -g CLAUDE_AGENT_DIR=${${(%):-%x}:A:h}
(( ${path[(Ie)$CLAUDE_AGENT_DIR/bin]} )) || path=($CLAUDE_AGENT_DIR/bin $path)

typeset -ga CLAUDE_AGENT_MODES=(manual acceptEdits plan auto)
typeset -g  CLAUDE_AGENT_MODE=${CLAUDE_AGENT_MODE:-manual}
typeset -g  CLAUDE_AGENT_ON=${CLAUDE_AGENT_ON:-0}
typeset -g  CLAUDE_AGENT_COLOR=${CLAUDE_AGENT_COLOR:-208}

# --- pure helpers (unit-tested) ---------------------------------------------

claude_agent_next_mode() {
  local i=${CLAUDE_AGENT_MODES[(Ie)$1]}
  print -r -- ${CLAUDE_AGENT_MODES[$(( i % $#CLAUDE_AGENT_MODES + 1 ))]}
}

# The command line that sends <message> in <mode>; empty for a blank line.
claude_agent_command() {
  local mode=$1 msg=$2
  [[ -z ${msg//[[:space:]]/} ]] && return 0
  if [[ ${msg//[[:space:]]/} == /new ]]; then
    print -r -- " claude-agent reset"
  else
    print -r -- " claude-agent ask --mode $mode -- ${(q)msg}"
  fi
}

# --- zle widgets --------------------------------------------------------------

[[ -o zle ]] || return 0

_claude_agent_marker() {
  region_highlight=(${region_highlight:#*memo=claude-agent})
  if (( CLAUDE_AGENT_ON )); then
    PREDISPLAY="✦ claude [$CLAUDE_AGENT_MODE] ❯ "
    region_highlight+=("P0 $(( ${#PREDISPLAY} - 1 )) fg=$CLAUDE_AGENT_COLOR,bold memo=claude-agent")
  else
    PREDISPLAY=""
  fi
}

# English isn't shell: mute syntax highlighting and history suggestions while chatting.
_claude_agent_set_helpers() {
  if (( CLAUDE_AGENT_ON )); then
    (( ${+ZSH_HIGHLIGHT_HIGHLIGHTERS} )) && {
      typeset -ga _claude_agent_saved_hl=($ZSH_HIGHLIGHT_HIGHLIGHTERS); ZSH_HIGHLIGHT_HIGHLIGHTERS=() }
    (( ${+widgets[autosuggest-disable]} )) && zle autosuggest-disable
  else
    (( ${+_claude_agent_saved_hl} )) && {
      ZSH_HIGHLIGHT_HIGHLIGHTERS=($_claude_agent_saved_hl); unset _claude_agent_saved_hl }
    (( ${+widgets[autosuggest-enable]} )) && zle autosuggest-enable
  fi
}

claude-agent-toggle() {
  (( CLAUDE_AGENT_ON = !CLAUDE_AGENT_ON ))
  _claude_agent_set_helpers
  _claude_agent_marker
  zle -R
}

claude-agent-cycle-mode() {
  if (( CLAUDE_AGENT_ON )); then
    CLAUDE_AGENT_MODE=$(claude_agent_next_mode $CLAUDE_AGENT_MODE)
    _claude_agent_marker
    zle -R
  else
    zle reverse-menu-complete
  fi
}

_claude_agent_accept_line() {
  (( CLAUDE_AGENT_ON )) || { zle .accept-line; return }

  local msg=$BUFFER
  if [[ ${msg//[[:space:]]/} == /exit ]]; then
    BUFFER=""; claude-agent-toggle; return
  fi
  local cmd=$(claude_agent_command $CLAUDE_AGENT_MODE $msg)
  [[ -z $cmd ]] && return

  # Leave the typed line on screen, run Claude below it, then redraw a fresh prompt.
  CURSOR=$#BUFFER
  zle -R
  zle -I
  print
  eval "$cmd" </dev/tty
  BUFFER=""
  _claude_agent_marker
}

_claude_agent_line_init() { _claude_agent_marker }

zle -N claude-agent-toggle
zle -N claude-agent-cycle-mode
zle -N accept-line _claude_agent_accept_line

autoload -Uz add-zle-hook-widget
add-zle-hook-widget line-init _claude_agent_line_init

() {
  local km key=${CLAUDE_AGENT_TOGGLE_KEY:-'^@'}
  for km in emacs viins vicmd; do
    bindkey -M $km $key claude-agent-toggle
    bindkey -M $km '^[[Z' claude-agent-cycle-mode
  done
}
