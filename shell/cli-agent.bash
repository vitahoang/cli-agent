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
# (`cli-agent warm` on toggle, on backend switch and after /new;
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

# ---- the prompt hook ------------------------------------------------------------

# Our function runs first in PROMPT_COMMAND, before the user's own entries. It
# does the work of a key press (toggle, enter, ...) and sets PS1 for the new
# prompt. Installed once: re-sourcing must not double it.
_cli_agent_precmd() {
  return 0
}

_cli_agent_install_precmd() {
  local -a pc=()
  local e re='(^|;)[[:space:]]*_cli_agent_precmd([[:space:]]*;|$)'
  # ${PROMPT_COMMAND@a} is "a" for an array and "" for a string (or unset):
  # a builtin test, so installing the hook forks nothing.
  if [[ ${PROMPT_COMMAND@a} == *a* ]]; then
    pc=("${PROMPT_COMMAND[@]}")
  elif [[ -n ${PROMPT_COMMAND-} ]]; then
    pc=("$PROMPT_COMMAND")
  fi
  # Already installed, as its own entry or inside a user's string: leave it.
  for e in "${pc[@]}"; do
    [[ $e =~ $re ]] && return 0
  done
  if [[ ${PROMPT_COMMAND@a} == *a* ]]; then
    PROMPT_COMMAND=(_cli_agent_precmd "${pc[@]}")
  else
    PROMPT_COMMAND="_cli_agent_precmd${pc[0]:+; ${pc[0]}}"
  fi
  return 0
}

_cli_agent_install_precmd
