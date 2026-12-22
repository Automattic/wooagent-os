//go:build unix

package cli

import (
	"os/exec"
	"syscall"
)

// detach puts cmd in its own process group, so that Ctrl+C on the daemon
// doesn't reach it or anything it starts.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
