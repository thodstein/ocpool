package netstack

import (
	"context"
	"time"
)

// ResumeThreshold — скачок времени между тиками, считающийся пробуждением
// (ТЗ: детектор скачка монотонных/системных часов > 30 секунд).
const ResumeThreshold = 30 * time.Second

// WakeDetector отслеживает пробуждение Windows по скачку системных часов.
// Windows-специфичное WM_POWERBROADCAST обрабатывается в tray, а этот детектор
// работает кроссплатформенно как второй независимый механизм.
type WakeDetector struct {
	interval  time.Duration
	threshold time.Duration
	onResume  func()
	last      time.Time
}

// NewWakeDetector создаёт детектор с тиком раз в 5 секунд.
func NewWakeDetector(onResume func()) *WakeDetector {
	return &WakeDetector{
		interval:  5 * time.Second,
		threshold: ResumeThreshold,
		onResume:  onResume,
		last:      time.Now(),
	}
}

// WithThreshold задаёт порог (для тестов).
func (w *WakeDetector) WithThreshold(d time.Duration) *WakeDetector {
	w.threshold = d
	return w
}

// Tick проверяет скачок часов в момент now. Возвращает true, если это пробуждение.
// Чистая функция состояния — удобно тестировать без реального сна.
func (w *WakeDetector) Tick(now time.Time) bool {
	if w.last.IsZero() {
		w.last = now
		return false
	}
	elapsed := now.Sub(w.last)
	w.last = now
	// Обычный тик ~interval. Скачок вперёд больше threshold означает сон/hibernate.
	if elapsed > w.threshold {
		if w.onResume != nil {
			w.onResume()
		}
		return true
	}
	return false
}

// Run запускает фоновый детектор до отмены ctx.
func (w *WakeDetector) Run(ctx context.Context) {
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			w.Tick(now)
		}
	}
}
