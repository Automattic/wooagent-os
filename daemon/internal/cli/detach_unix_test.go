//go:build unix

package cli

import (
	"syscall"
	"testing"
)

func TestOpenerCommand_OwnProcessGroup(t *testing.T) {
	cmd := openerCommand("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if own := syscall.Getpgrp(); pgid == own {
		t.Errorf("opener is in process group %d, the same as this process", own)
	}
}
