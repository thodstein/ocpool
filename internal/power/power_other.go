//go:build !windows

// Package power — кроссплатформенная заглушка WM_POWERBROADCAST.
// На не-Windows пробуждение отслеживает netstack.WakeDetector.
package power

import "context"

// Start на не-Windows просто возвращает готовый канал.
func Start(ctx context.Context, _ func()) (<-chan struct{}, error) {
	ready := make(chan struct{})
	close(ready)
	return ready, nil
}
