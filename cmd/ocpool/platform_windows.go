//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func isWindows() bool { return true }

var (
	kernel32DLL       = windows.NewLazySystemDLL("kernel32.dll")
	procGetConsoleWnd = kernel32DLL.NewProc("GetConsoleWindow")
	procAllocConsole  = kernel32DLL.NewProc("AllocConsole")
)

func getConsoleWindow() uintptr {
	r, _, _ := procGetConsoleWnd.Call()
	return r
}

// detectConsole возвращает writer для отладочного вывода в консоль.
//   - --console в GUI-сборке: выделяет новую консоль (AllocConsole);
//   - console-сборка, запущенная из терминала: использует os.Stderr;
//   - GUI-сборка без флага: nil (только файловый лог).
func detectConsole(force bool) io.Writer {
	if force {
		_, _, _ = procAllocConsole.Call()
		if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stdout = f
			os.Stderr = f
			return f
		}
	}
	if getConsoleWindow() != 0 {
		return os.Stderr
	}
	return nil
}

// openBrowser открывает URL в браузере по умолчанию без консольного окна.
func openBrowser(u string) error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
