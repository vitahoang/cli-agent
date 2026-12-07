package doctor

import "strings"

// TabEnv is what the tab-environment check looks at.
type TabEnv struct {
	// On: the main session runs each tab's commands with that tab's
	// environment (session.tab_env, main scope, a platform with warm
	// sessions).
	On bool
	// AllowFiles are the Claude settings files (display names) whose
	// permissions.allow holds Bash(...) rules.
	AllowFiles []string
}

// checkTabEnv warns that Bash allow rules will not match while per-tab
// environments are on: the hook rewrites each command (it puts a prefix
// before it), and Claude Code matches rules against the rewritten command.
func checkTabEnv(in Inputs) Check {
	const name = "tab environment"
	if !in.TabEnv.On {
		return Check{Name: name, Status: Pass, Detail: "off (session.tab_env is false, or no main session)"}
	}
	if len(in.TabEnv.AllowFiles) == 0 {
		return Check{Name: name, Status: Pass, Detail: "on: each tab's commands run with that tab's environment"}
	}
	return Check{Name: name, Status: Warn,
		Detail: "Bash(...) allow rules in " + strings.Join(in.TabEnv.AllowFiles, ", ") +
			" will not match in the main session: its commands are rewritten (a prefix sets the tab's environment)",
		Hint: "set `cli-agent config set session.tab_env false` to keep those rules working (commands then see the environment the Claude process started with), or accept being asked each time"}
}
