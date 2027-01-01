//go:build windows

package aistudio

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procShowWindow               = user32.NewProc("ShowWindow")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
)

// FindChrome возвращает путь к установленному Google Chrome (или "").
func FindChrome() string {
	if p := chromeFromRegistry(); p != "" {
		return p
	}
	candidates := []string{
		filepath.Join(os.Getenv("PROGRAMFILES"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("PROGRAMFILES(X86)"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, p := range candidates {
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func chromeFromRegistry() string {
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		k, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\chrome.exe`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, verr := k.GetStringValue("")
		_ = k.Close()
		if verr != nil {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		if v != "" && fileExists(v) {
			return v
		}
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// killProcessTree завершает дерево процессов Chrome.
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// signalCloseProcessTree просит Chrome закрыться мягко (WM_CLOSE), без /F.
func signalCloseProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = exec.Command("taskkill", "/T", "/PID", strconv.Itoa(pid)).Run()
}

// killStaleBridge завершает осиротевший Chrome моста, если PID из pid-файла
// всё ещё принадлежит chrome.exe (защита от переиспользования PID).
func killStaleBridge(pidFile string) {
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 || pid == os.Getpid() {
		return
	}
	out, oerr := exec.Command("tasklist", "/FI", "PID eq "+strconv.Itoa(pid), "/FO", "CSV", "/NH").Output()
	if oerr != nil {
		return
	}
	if strings.Contains(strings.ToLower(string(out)), "chrome.exe") {
		killProcessTree(pid)
	}
}

// minimizeProcessWindows сворачивает окна процесса (наш отдельный Chrome),
// чтобы мост не мешал пользователю. Best-effort.
func minimizeProcessWindows(pid int) {
	if pid <= 0 {
		return
	}
	cb := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var wpid uint32
		_, _, _ = procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
		if int(wpid) == pid {
			if vis, _, _ := procIsWindowVisible.Call(hwnd); vis != 0 {
				_, _, _ = procShowWindow.Call(hwnd, 6) // SW_MINIMIZE
			}
		}
		return 1
	})
	_, _, _ = procEnumWindows.Call(cb, 0)
}
