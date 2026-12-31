//go:build !windows

// Package toast — кроссплатформенная заглушка (Toast — Windows-функция).
package toast

// Show на не-Windows ничего не делает.
func Show(_, _ string) error { return nil }
