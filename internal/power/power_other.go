//go:build !windows

// Package power — кроссплатформенная реализация без WM_POWERBROADCAST.
// На не-Windows пробуждение системы отслеживает netstack.WakeDetector.
package power

import "context"

// Start на не-Windows сразу возвращает готовый канал; отслеживание сна
// выполняет netstack.WakeDetector.
func Start(ctx context.Context, _ func()) (<-chan struct{}, error) {
	ready := make(chan struct{})
	close(ready)
	return ready, nil
}
