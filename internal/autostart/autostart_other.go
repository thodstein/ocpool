//go:build !windows

// Package autostart — кроссплатформенная реализация без реестра Windows
// (целевая ОС продукта — Windows; на Linux нужна для сборки и тестов).
package autostart

// Enabled на не-Windows всегда false.
func Enabled() bool { return false }

// SetEnabled на не-Windows не имеет эффекта и возвращает nil.
func SetEnabled(_ bool) error { return nil }
