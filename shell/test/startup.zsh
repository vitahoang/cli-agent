#!/usr/bin/env zsh
# Start-up budget (spec §5, plan T10): sourcing the plugin must add < 20 ms to
# an interactive zsh start. Compares the median of N runs of `zsh -i -c exit`
# with and without the plugin, each in a throwaway ZDOTDIR.
#
#   zsh shell/test/startup.zsh [plugin-file]   (default: repo cli-agent.plugin.zsh)
emulate -L zsh
zmodload zsh/datetime

local root=${0:A:h:h:h}
local plugin=${1:-$root/cli-agent.plugin.zsh}
local -i runs=${CLI_AGENT_STARTUP_RUNS:-20}
local -F budget_ms=${CLI_AGENT_STARTUP_BUDGET_MS:-20}
local tmp=$(mktemp -d)
trap 'rm -rf $tmp' EXIT

mkdir -p $tmp/base $tmp/plug
print -r -- ': base' > $tmp/base/.zshrc
print -r -- "source ${(q)plugin}" > $tmp/plug/.zshrc

median_ms() { # median_ms <zdotdir>
  local -a t; local -F s; local i
  for i in {1..$runs}; do
    s=$EPOCHREALTIME
    ZDOTDIR=$1 zsh -i -c exit </dev/null >/dev/null 2>&1
    t+=$(( (EPOCHREALTIME - s) * 1000 ))
  done
  t=(${(n)t})
  print -r -- $t[$(( (runs + 1) / 2 ))]
}

median_ms $tmp/base >/dev/null   # warm caches
local -F base=$(median_ms $tmp/base) plug=$(median_ms $tmp/plug)
local -F delta=$(( plug - base ))
printf 'startup: base %.1f ms, with plugin %.1f ms, delta %.1f ms (budget %.0f ms)\n' \
  $base $plug $delta $budget_ms
if (( delta < budget_ms )); then
  print -r -- "ok   startup_budget"
else
  print -r -- "FAIL startup_budget"
  return 1
fi
