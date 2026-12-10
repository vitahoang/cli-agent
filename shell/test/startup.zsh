#!/usr/bin/env zsh
# Start-up budget (spec §5, plan T10 and A10): sourcing the integration must
# add < 20 ms to an interactive shell start. Compares the median of N runs of
# `<shell> -i -c exit` with and without the integration, each in a throwaway
# rc file. zsh and bash; a shell that is missing, or too old for the
# integration, is skipped with a notice.
#
#   zsh shell/test/startup.zsh [plugin-zsh] [plugin-bash]
#
# Each shell sources its own plugin (cli-agent.plugin.zsh, cli-agent.plugin.bash)
# unless a file is given: one argument is used for both shells (a deliberately
# slow plugin, say), two set them one by one. A shell whose plugin file is
# missing is skipped, so a half-built tree cannot pass on an empty rc file.
#
# T_BASH picks the bash under test (default: bash on PATH).
emulate -L zsh
zmodload zsh/datetime

local root=${0:A:h:h:h}
local plugin_zsh=${1:-$root/cli-agent.plugin.zsh}
local plugin_bash=${2:-${1:-$root/cli-agent.plugin.bash}}
local -i runs=${CLI_AGENT_STARTUP_RUNS:-20}
local -F budget_ms=${CLI_AGENT_STARTUP_BUDGET_MS:-20}
local bash=${T_BASH:-bash}
local tmp=$(mktemp -d)
trap 'rm -rf $tmp' EXIT

# One rc file per shell in each folder: .zshrc for zsh (ZDOTDIR), .bashrc for
# bash (--rcfile). ZDOTDIR is set for both; bash ignores it.
mkdir -p $tmp/base $tmp/plug
print -r -- ': base' > $tmp/base/.zshrc
print -r -- "source ${(q)plugin_zsh}" > $tmp/plug/.zshrc
print -r -- ': base' > $tmp/base/.bashrc
print -r -- "source ${(q)plugin_bash}" > $tmp/plug/.bashrc

# start_ms <home> <shell>: one interactive start of that shell in that home.
start_ms() {
  local home=$1 shell=$2
  local -F s=$EPOCHREALTIME
  case $shell in
    zsh)  HOME=$home ZDOTDIR=$home zsh -i -c exit </dev/null >/dev/null 2>&1 ;;
    bash) HOME=$home $bash --rcfile $home/.bashrc -i -c exit </dev/null >/dev/null 2>&1 ;;
  esac
  print -r -- $(( (EPOCHREALTIME - s) * 1000 ))
}

median_ms() { # median_ms <home> <shell>
  local -a t; local i
  for i in {1..$runs}; do t+=($(start_ms $1 $2)); done
  t=(${(n)t})
  print -r -- $t[$(( (runs + 1) / 2 ))]
}

integer fail=0
budget() { # budget <shell>
  local shell=$1
  median_ms $tmp/base $shell >/dev/null   # warm caches
  local -F base=$(median_ms $tmp/base $shell) plug=$(median_ms $tmp/plug $shell)
  local -F delta=$(( plug - base ))
  printf 'startup: %s base %.1f ms, with plugin %.1f ms, delta %.1f ms (budget %.0f ms)\n' \
    $shell $base $plug $delta $budget_ms
  if (( delta < budget_ms )); then
    print -r -- "ok   startup_budget_$shell"
  else
    print -r -- "FAIL startup_budget_$shell"
    fail=1
  fi
}

if [[ -r $plugin_zsh ]]; then
  budget zsh
else
  print -r -- "skip: no zsh plugin at $plugin_zsh"
fi

# bash: the integration needs 4.4; older ones refuse to load, so there is
# nothing to measure.
if ! command -v "$bash" >/dev/null 2>&1; then
  print -r -- "skip: bash not installed"
elif ! "$bash" -c '(( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) ))'; then
  print -r -- "skip: bash older than 4.4 ($("$bash" -c 'echo $BASH_VERSION'))"
elif [[ ! -r $plugin_bash ]]; then
  print -r -- "skip: no bash plugin at $plugin_bash"
else
  budget bash
fi

(( fail == 0 ))
