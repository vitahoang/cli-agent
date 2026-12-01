package cli

import (
	"bytes"
	"strings"
	"testing"
)

func run(t *testing.T, version string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := NewRoot(version).Run(args, Env{Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }})
	return code, out.String(), errb.String()
}

func TestVersionPrintsVersion(t *testing.T) {
	code, out, _ := run(t, "1.2.3", "version")
	if code != 0 || out != "cli-agent 1.2.3\n" {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestUnknownCommandExits2WithUsage(t *testing.T) {
	code, out, errs := run(t, "dev", "bogus")
	if code != 2 || out != "" || !strings.Contains(errs, "unknown command") || !strings.Contains(errs, "Usage:") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errs)
	}
}

func TestNoArgsPrintsUsageExit2(t *testing.T) {
	code, _, errs := run(t, "dev")
	if code != 2 || !strings.Contains(errs, "Usage:") {
		t.Fatalf("code=%d err=%q", code, errs)
	}
}

func TestUsageListsRegisteredCommands(t *testing.T) {
	_, _, errs := run(t, "dev", "bogus")
	if !strings.Contains(errs, "version") {
		t.Fatalf("usage lacks version: %q", errs)
	}
}

func TestHelpFlagsPrintUsageToStdoutExit0(t *testing.T) {
	for _, a := range []string{"-h", "--help", "help"} {
		code, out, errs := run(t, "dev", a)
		if code != 0 || !strings.Contains(out, "Usage:") || errs != "" {
			t.Errorf("%s: code=%d out=%q err=%q", a, code, out, errs)
		}
	}
}

func TestVersionWithExtraArgsExits2(t *testing.T) {
	code, out, _ := run(t, "dev", "version", "extra")
	if code != 2 || out != "" {
		t.Fatalf("code=%d out=%q", code, out)
	}
}
