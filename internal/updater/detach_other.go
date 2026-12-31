//go:build !windows

package updater

import (
	"os/exec"
	"syscall"
)

// configureDetached запускает новый процесс в собственной сессии.
func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
