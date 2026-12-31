//go:build !windows

// Package autostart — кроссплатформенная заглушка (целевая ОС продукта — Windows).
package autostart

// Enabled на не-Windows всегда false.
func Enabled() bool { return false }

// SetEnabled на не-Windows ничего не делает.
func SetEnabled(_ bool) error { return nil }
