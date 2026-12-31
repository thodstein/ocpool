//go:build !windows

package main

import (
	"io"
	"os"
	"os/exec"
	"runtime"
)

func isWindows() bool { return false }

func detectConsole(force bool) io.Writer {
	if force {
		return os.Stderr
	}
	return nil
}

func openBrowser(u string) error {
	cmdName := "xdg-open"
	if runtime.GOOS == "darwin" {
		cmdName = "open"
	}
	cmd := exec.Command(cmdName, u)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
