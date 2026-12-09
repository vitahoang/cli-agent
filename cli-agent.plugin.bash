# cli-agent: plugin entry point for oh-my-bash, bash-it and plain `source`.
# Load it from ~/.bashrc: source <path>/cli-agent.plugin.bash
_cli_agent_entry_dir=${BASH_SOURCE[0]%/*}
[[ $_cli_agent_entry_dir == "${BASH_SOURCE[0]}" ]] && _cli_agent_entry_dir=.
source "$_cli_agent_entry_dir/shell/cli-agent.bash"
unset _cli_agent_entry_dir
