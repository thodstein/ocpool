//go:build !windows

package tray

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
)

var (
	otherOnce sync.Once
	otherQuit = make(chan struct{})
)

// Run на не-Windows ждёт сигнала завершения или вызова Quit.
func Run(actions Actions) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	select {
	case <-sig:
	case <-otherQuit:
	}
	if actions.Quit != nil {
		actions.Quit()
	}
}

// Quit завершает Run на не-Windows.
func Quit() {
	otherOnce.Do(func() { close(otherQuit) })
}
