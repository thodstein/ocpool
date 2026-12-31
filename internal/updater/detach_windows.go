//go:build windows

package updater

import (
	"os/exec"
	"syscall"
)

// configureDetached запускает новый процесс отдельно от родителя, без
// наследования консоли и без привязки к Job Object старого процесса.
func configureDetached(cmd *exec.Cmd) {
	const (
		detachedProcess       = 0x00000008
		createNewProcessGroup = 0x00000200
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: detachedProcess | createNewProcessGroup,
	}
}
