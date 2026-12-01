//go:build linux

package proc

import (
	"os/exec"
	"syscall"
	"testing"
)

func TestStartSetsPdeathsigAndProcessGroup(t *testing.T) {
	cmd := exec.Command("true")
	if err := Start(cmd); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	if cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL || !cmd.SysProcAttr.Setpgid {
		t.Fatalf("attr = %+v", cmd.SysProcAttr)
	}
}
