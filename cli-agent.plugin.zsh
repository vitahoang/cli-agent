# cli-agent: plugin entry point for oh-my-zsh, antidote, zinit, zplug, antigen
# and plain `source`. Load it before zsh-syntax-highlighting.
source "${${(%):-%x}:A:h}/shell/cli-agent.zsh"
