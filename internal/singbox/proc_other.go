//go:build !windows

// Не-Windows реализация платформенных примитивов. Job Object — уникальная
// Windows-возможность, поэтому здесь её нет (no-op). Сам процесс sing-box
// запускается и останавливается в общей части (lifecycle.go) через os/exec
// и Process.Kill; эти заглушки покрывают только job-обёртку и атрибуты запуска.
package singbox

import "os/exec"

// jobHandle на POSIX-системах не используется.
type jobHandle uintptr

// applySysProcAttr ничего не делает: на Linux процесс запускается обычно.
func applySysProcAttr(_ *exec.Cmd) {}

// newKillOnCloseJob на POSIX не создаёт job.
func newKillOnCloseJob() (jobHandle, error) { return 0, nil }

// assignProcessToJob на POSIX — no-op; остановка идёт через Process.Kill.
func assignProcessToJob(_ jobHandle, _ int) error { return nil }

// closeJobHandle на POSIX — no-op.
func closeJobHandle(_ jobHandle) {}
