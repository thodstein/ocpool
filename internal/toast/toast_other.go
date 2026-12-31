//go:build !windows

// Package toast — кроссплатформенная реализация без Windows Toast API.
package toast

// Show на не-Windows не имеет эффекта (Toast — функция Windows).
func Show(_, _ string) error { return nil }
