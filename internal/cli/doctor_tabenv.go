package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/vitahoang/cli-agent/internal/config"
	"github.com/vitahoang/cli-agent/internal/doctor"
)

// tabEnvInput gathers the tab-environment check's input: whether the main
// session would use the per-tab environment, and which Claude settings
// files hold Bash(...) allow rules (offline: it only reads files).
func tabEnvInput(env Env) doctor.TabEnv {
	cfg, err := loadConfigFor(env)
	if err != nil {
		cfg = config.Defaults() // the config check reports the error
	}
	t := doctor.TabEnv{On: cfg.Session.TabEnv && scopeOf(env, cfg) == config.ScopeMain && daemonSupported()}
	if t.On {
		t.AllowFiles = bashAllowFiles(homeDir(env))
	}
	return t
}

// bashAllowFiles lists (as ~/-relative names) the Claude settings files the
// main session reads, which runs from $HOME, whose permissions.allow has an
// entry starting with "Bash(": ~/.claude/settings.json (user settings, and
// also the project settings of $HOME) and ~/.claude/settings.local.json.
// Missing or malformed files are skipped. Only the file names are returned,
// never the rules.
func bashAllowFiles(home string) []string {
	if home == "" {
		return nil
	}
	var out []string
	for _, name := range []string{"settings.json", "settings.local.json"} {
		b, err := os.ReadFile(filepath.Join(home, ".claude", name))
		if err != nil {
			continue
		}
		var st struct {
			Permissions struct {
				Allow []any `json:"allow"`
			} `json:"permissions"`
		}
		if json.Unmarshal(b, &st) != nil {
			continue
		}
		for _, a := range st.Permissions.Allow {
			if s, ok := a.(string); ok && strings.HasPrefix(s, "Bash(") {
				out = append(out, "~/.claude/"+name)
				break
			}
		}
	}
	return out
}
