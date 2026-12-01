# 1. Core is a single Go binary; shells get thin integrations

**Context.** The tool must run on Linux, macOS and Windows, in zsh, bash, fish and PowerShell, and ship via Homebrew, Scoop, winget, Linux packages and shell plugin managers. A zsh+jq prototype worked but cannot serve Windows/PowerShell.

**Decision.** The user chose **Go** (over Rust and Node). All logic lives in one `cli-agent` binary; each shell gets a small integration script for keys, marker and Enter handling.

**Consequences.** One cross-compiled artifact per OS/arch, released with GoReleaser (which also generates the Homebrew tap, Scoop manifest, winget manifest, deb/rpm). No runtime dependency on jq/Python/Node. Shell scripts stay small enough to keep consistent by hand.
