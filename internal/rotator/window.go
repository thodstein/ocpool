// Package rotator — высокопроизводительный движок ротации OCPool:
// стратегии выбора ключей, скользящие окна RPM, EWMA TTFB, конечный автомат
// состояний, Circuit Breaker и Cross-Pool Fallback.
package rotator

import "time"

// slidingWindow — кольцевой (по сути — упорядоченный) буфер меток времени
// запросов аккаунта. Хранит метки за последние 60 минут, что позволяет
// обслуживать и 60-секундное RPM-окно, и 60-минутную статистику least_used.
// Все операции вызываются под глобальным мьютексом Engine.
type slidingWindow struct {
	stamps []time.Time
}

const windowRetention = 60 * time.Minute

func (w *slidingWindow) add(now time.Time) {
	w.stamps = append(w.stamps, now)
	w.prune(now)
}

// prune удаляет метки старше 60 минут.
func (w *slidingWindow) prune(now time.Time) {
	cutoff := now.Add(-windowRetention)
	// Метки добавляются по возрастанию — ищем первую свежую.
	i := 0
	for i < len(w.stamps) && w.stamps[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		// Копируем, чтобы не удерживать вытесненный массив.
		kept := make([]time.Time, len(w.stamps)-i)
		copy(kept, w.stamps[i:])
		w.stamps = kept
	}
}

// count возвращает число меток в окне длительности d до now.
func (w *slidingWindow) count(now time.Time, d time.Duration) int {
	cutoff := now.Add(-d)
	n := 0
	for _, t := range w.stamps {
		if !t.Before(cutoff) {
			n++
		}
	}
	return n
}

// oldestInWindow возвращает самую старую метку внутри окна d.
func (w *slidingWindow) oldestInWindow(now time.Time, d time.Duration) (time.Time, bool) {
	cutoff := now.Add(-d)
	for _, t := range w.stamps {
		if !t.Before(cutoff) {
			return t, true
		}
	}
	return time.Time{}, false
}

// minuteCount — число запросов за последние 60 минут.
func (w *slidingWindow) minuteCount(now time.Time) int {
	return w.count(now, 60*time.Minute)
}
