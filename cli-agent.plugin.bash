# cli-agent: plugin entry point for oh-my-bash, bash-it and plain `source`.
# Load it from ~/.bashrc: source <path>/cli-agent.plugin.bash
# bash-it links this file into its own folder. bash cannot read a link's target
# without starting a process, and loading must spawn none, so the link is not
# resolved: with no shell/cli-agent.bash next to this file, set CLI_AGENT_ROOT
# to the repo (or source the real file).
_cli_agent_entry_dir=${BASH_SOURCE[0]%/*}
[[ $_cli_agent_entry_dir == "${BASH_SOURCE[0]}" ]] && _cli_agent_entry_dir=.
if [[ -f $_cli_agent_entry_dir/shell/cli-agent.bash ]]; then
  source "$_cli_agent_entry_dir/shell/cli-agent.bash"
elif [[ -n ${CLI_AGENT_ROOT-} && -f $CLI_AGENT_ROOT/shell/cli-agent.bash ]]; then
  source "$CLI_AGENT_ROOT/shell/cli-agent.bash"
else
  printf 'cli-agent: cannot find shell/cli-agent.bash next to %s; source the real file, not a link\n' \
    "${BASH_SOURCE[0]}" >&2
fi
unset _cli_agent_entry_dir
