//go:build !windows

package aistudio

import (
	"os"
	"os/exec"
	"syscall"
)

// FindChrome ищет Chrome/Chromium в стандартных путях POSIX-систем.
func FindChrome() string {
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			return p
		}
	}
	for _, p := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	} {
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// killProcessTree завершает процесс Chrome.
func killProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}

// signalCloseProcessTree просит Chrome закрыться мягко (SIGTERM).
func signalCloseProcessTree(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
}

// killStaleBridge — вне Windows не требуется (Chrome моста живёт в группе процессов).
func killStaleBridge(string) {}

// minimizeProcessWindows — no-op вне Windows.
func minimizeProcessWindows(int) {}
