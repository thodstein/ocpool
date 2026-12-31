//go:build windows

// Windows-специфичная обёртка процесса sing-box: CREATE_NO_WINDOW и Job Object
// с флагом KILL_ON_JOB_CLOSE, чтобы дочерний sing-box гарантированно убивался
// при остановке менеджера даже после падения OCPool.
package singbox

import (
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// jobHandle — дескриптор Windows Job Object (windows.Handle).
type jobHandle windows.Handle

// createNoWindowFlag — CREATE_NO_WINDOW (0x08000000): не создавать консольное окно.
const createNoWindowFlag = 0x08000000

// applySysProcAttr настраивает запуск без всплывающего консольного окна.
func applySysProcAttr(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createNoWindowFlag
}

// newKillOnCloseJob создаёт Job Object с KILL_ON_JOB_CLOSE. Когда все дескрипторы
// job закрыты (или процесс-владелец умирает), Windows завершает все процессы в job.
func newKillOnCloseJob() (jobHandle, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("singbox: CreateJobObject: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		h,
		uint32(windows.JobObjectExtendedLimitInformation),
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(h)
		return 0, fmt.Errorf("singbox: SetInformationJobObject(KILL_ON_JOB_CLOSE): %w", err)
	}
	return jobHandle(h), nil
}

// assignProcessToJob помещает уже запущенный процесс в Job Object.
func assignProcessToJob(job jobHandle, pid int) error {
	if job == 0 || pid <= 0 {
		return nil
	}
	const desiredAccess = windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE
	ph, err := windows.OpenProcess(desiredAccess, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("singbox: OpenProcess(pid=%d): %w", pid, err)
	}
	defer windows.CloseHandle(ph)
	if err := windows.AssignProcessToJobObject(windows.Handle(job), ph); err != nil {
		return fmt.Errorf("singbox: AssignProcessToJobObject(pid=%d): %w", pid, err)
	}
	return nil
}

// closeJobHandle закрывает дескриптор job; срабатывает KILL_ON_JOB_CLOSE.
func closeJobHandle(job jobHandle) {
	if job != 0 {
		_ = windows.CloseHandle(windows.Handle(job))
	}
}
