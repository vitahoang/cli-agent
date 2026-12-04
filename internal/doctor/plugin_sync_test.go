package doctor

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// The plugin's exported number and the binary's constant must not drift.
func TestPluginProtocolMatchesShellPlugin(t *testing.T) {
	b, err := os.ReadFile("../../shell/cli-agent.zsh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^export CLI_AGENT_PLUGIN_VERSION=(\d+)$`).FindSubmatch(b)
	if m == nil {
		t.Fatal("shell/cli-agent.zsh does not export CLI_AGENT_PLUGIN_VERSION")
	}
	if n, _ := strconv.Atoi(string(m[1])); n != PluginProtocol {
		t.Fatalf("plugin exports %d, binary expects %d", n, PluginProtocol)
	}
}
