//go:build windows

// Package autostart управляет автозапуском OCPool через HKCU\...\Run.
package autostart

import (
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName  = "OCPool"
)

func runKey() (registry.Key, error) {
	return registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
}

func exeCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return `"` + exe + `" --minimized`, nil
}

// Enabled сообщает, зарегистрирован ли автозапуск.
func Enabled() bool {
	k, err := runKey()
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue(valueName)
	if err != nil {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return v != ""
	}
	// Считаем включённым, если значение указывает на текущий exe.
	return strings.Contains(strings.ToLower(v), strings.ToLower(exe))
}

// SetEnabled включает/выключает автозапуск с флагом --minimized.
func SetEnabled(enabled bool) error {
	k, err := runKey()
	if err != nil {
		return err
	}
	defer k.Close()
	if !enabled {
		err := k.DeleteValue(valueName)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	cmd, err := exeCommand()
	if err != nil {
		return err
	}
	return k.SetStringValue(valueName, cmd)
}
