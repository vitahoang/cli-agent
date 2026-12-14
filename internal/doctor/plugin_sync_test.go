package doctor

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// The plugin's exported number and the binary's constant must not drift.
func TestPluginProtocolMatchesShellPlugin(t *testing.T) {
	for _, f := range []string{"../../shell/cli-agent.zsh", "../../shell/cli-agent.bash"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(`(?m)^export CLI_AGENT_PLUGIN_VERSION=(\d+)$`).FindSubmatch(b)
		if m == nil {
			t.Fatalf("%s does not export CLI_AGENT_PLUGIN_VERSION", f)
		}
		if n, _ := strconv.Atoi(string(m[1])); n != PluginProtocol {
			t.Fatalf("%s exports %d, binary expects %d", f, n, PluginProtocol)
		}
	}
}
