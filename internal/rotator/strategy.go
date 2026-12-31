package rotator

import (
	"context"
	"sort"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/storage"
)

// stickyKey строит ключ привязки сессии к аккаунту.
func stickyKey(poolID, sessionHash string) string {
	return poolID + "|" + sessionHash
}

// availabilityLocked проверяет, может ли аккаунт получить новый запрос.
// Возвращает available=true и capacityBlocked=true, если ключ здоров, но временно
// исчерпана пропускная способность (in-flight/RPM) — тогда имеет смысл подождать.
func (e *Engine) availabilityLocked(a *storage.Account, pool *storage.Pool, req SelectRequest) (available bool, capacityBlocked bool) {
	if req.Exclude != nil && req.Exclude[a.ID] {
		return false, false
	}
	switch a.State {
	case storage.StateDisabled, storage.StateInvalid, storage.StateDraining:
		return false, false
	}
	now := e.now()
	if a.CooldownUntil != nil && a.CooldownUntil.After(now) {
		// Активный cooldown (включая SOFT_RPM_PAUSED) — жёсткое исключение до истечения.
		if a.State == storage.StateSoftRPM {
			return false, true
		}
		return false, false
	}

	maxConc := pool.MaxConcurrentPerKey
	if maxConc <= 0 {
		maxConc = 1
	}
	if e.inflight[a.ID] >= maxConc {
		return false, true
	}

	limit := EffectiveRPMLimit(a, pool)
	w := e.windows[a.ID]
	if w == nil {
		w = &slidingWindow{}
		e.windows[a.ID] = w
	}
	if limit > 0 && w.count(now, 60*time.Second) >= limit {
		// Упреждающая пауза до освобождения самого старого слота.
		e.markSoftPausedLocked(a, pool, w, now)
		return false, true
	}
	return true, false
}

// markSoftPausedLocked переводит ключ в SOFT_RPM_PAUSED до освобождения окна.
func (e *Engine) markSoftPausedLocked(a *storage.Account, pool *storage.Pool, w *slidingWindow, now time.Time) {
	until := now.Add(60 * time.Second)
	if oldest, ok := w.oldestInWindow(now, 60*time.Second); ok {
		until = oldest.Add(60 * time.Second).Add(100 * time.Millisecond)
	}
	if ri, ok := e.rate[a.ID]; ok && !ri.ResetRequests.IsZero() && ri.ResetRequests.After(now) {
		until = ri.ResetRequests.Add(100 * time.Millisecond)
	}
	if a.State != storage.StateSoftRPM {
		a.State = storage.StateSoftRPM
		u := until
		a.CooldownUntil = &u
		e.metrics.ProactivePauses.Add(1)
		e.metrics.Saved429.Add(1)
		id := a.ID
		step := a.BackoffStep
		go func() {
			_ = e.store.SetAccountState(context.Background(), id, storage.StateSoftRPM, &u, step,
				"упреждающая пауза RPM-окна", nil)
		}()
		if e.hub != nil {
			e.hub.Publish(events.TypeState, map[string]any{
				"account_id": id, "state": storage.StateSoftRPM, "until": u,
			})
		}
	}
}

// pickLocked выбирает аккаунт по стратегии пула. Вызывается под e.mu.
// Второй возврат — признак того, что отказ связан с временной ёмкостью (можно подождать).
func (e *Engine) pickLocked(pe *poolCache, req SelectRequest) (*Selection, bool) {
	pool := pe.pool
	now := e.now()

	type cand struct {
		a        *storage.Account
		capacity bool
	}
	var available []*storage.Account
	capacityBlocked := false
	for _, a := range pe.accounts {
		ok, cap := e.availabilityLocked(a, pool, req)
		if ok {
			available = append(available, a)
		} else if cap {
			capacityBlocked = true
		}
	}
	if len(available) == 0 {
		return nil, capacityBlocked
	}

	sessionHash := crypto.HashSession(req.SessionKey)
	key := stickyKey(pool.ID, sessionHash)
	ttl := time.Duration(pool.StickyTTLsec) * time.Second
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}

	var chosen *storage.Account

	switch pool.Strategy {
	case storage.StrategyStickyFailover:
		chosen = e.pickStickyFailover(pool, available, key, ttl, now)
	case storage.StrategyRoundRobin:
		chosen = e.pickRoundRobin(pool, available)
	case storage.StrategyLeastUsed:
		chosen = e.pickLeastUsed(available, now)
	case storage.StrategyWeightedCycle:
		chosen = e.pickWeighted(pool, available)
	case storage.StrategyBurstSticky, "":
		chosen = e.pickBurstSticky(pool, available, key, ttl, now)
	default:
		// Неизвестная стратегия не должна ломать прокси — используем burst_sticky.
		chosen = e.pickBurstSticky(pool, available, key, ttl, now)
	}

	if chosen == nil {
		return nil, capacityBlocked
	}
	return e.finalizeSelection(pool, chosen, req, sessionHash, now), false
}

// finalizeSelection обновляет счётчики и строит Selection.
func (e *Engine) finalizeSelection(pool *storage.Pool, a *storage.Account, req SelectRequest, sessionHash string, now time.Time) *Selection {
	e.inflight[a.ID]++
	w := e.windows[a.ID]
	if w == nil {
		w = &slidingWindow{}
		e.windows[a.ID] = w
	}
	w.add(now)
	// Аккаунт мог быть в истёкшем cooldown как trial — переводим в ACTIVE в памяти;
	// окончательно состояние подтвердит ReportSuccess/ReportFailure.
	if a.State != storage.StateActive && a.State != storage.StateSoftRPM {
		// trial: оставляем состояние до ответа, но снимаем просроченный cooldown.
		if a.CooldownUntil != nil && !a.CooldownUntil.After(now) {
			a.CooldownUntil = nil
		}
	}
	sessionID := crypto.DeriveSessionID(req.SessionKey, a.ID, e.salt, now)
	return &Selection{
		Pool:        pool,
		Account:     a,
		SessionID:   sessionID,
		SessionHash: sessionHash,
	}
}

// pickBurstSticky — стратегия по умолчанию: липкость к быстрому ключу сессии
// и spillover на самый быстрый свободный при параллельной нагрузке.
func (e *Engine) pickBurstSticky(pool *storage.Pool, available []*storage.Account, key string, ttl time.Duration, now time.Time) *storage.Account {
	// Ищем действующую привязку.
	if b, ok := e.sticky[key]; ok && now.Sub(b.at) < ttl {
		for _, a := range available {
			if a.ID == b.accountID && e.inflight[a.ID] == 0 {
				e.sticky[key] = stickyBinding{accountID: a.ID, at: now}
				return a
			}
		}
		// Основной ключ занят/недоступен — spillover БЕЗ перезаписи привязки,
		// чтобы после освобождения окна сессия вернулась на тёплый кэш.
		return e.fastestFree(available, now)
	}
	// Новая сессия: выбираем самый быстрый/свободный ключ и привязываем.
	a := e.fastestFree(available, now)
	if a != nil {
		e.sticky[key] = stickyBinding{accountID: a.ID, at: now}
	}
	return a
}

// fastestFree выбирает ключ с минимальным EWMA TTFB; при равенстве —
// с минимальным in-flight и самым давним использованием.
func (e *Engine) fastestFree(available []*storage.Account, now time.Time) *storage.Account {
	if len(available) == 0 {
		return nil
	}
	sort.SliceStable(available, func(i, j int) bool {
		ai, aj := available[i], available[j]
		ei := ai.EWMATTFBMs
		ej := aj.EWMATTFBMs
		if ei <= 0 {
			ei = 1e12 // неизвестная задержка — пониженный приоритет
		}
		if ej <= 0 {
			ej = 1e12
		}
		if ei != ej {
			return ei < ej
		}
		if e.inflight[ai.ID] != e.inflight[aj.ID] {
			return e.inflight[ai.ID] < e.inflight[aj.ID]
		}
		return lastUsedBefore(ai, aj)
	})
	return available[0]
}

func lastUsedBefore(a, b *storage.Account) bool {
	if a.LastUsedAt == nil && b.LastUsedAt == nil {
		return false // равны: сохраняем стабильный порядок
	}
	if a.LastUsedAt == nil {
		return true // никогда не использовался — раньше использованного
	}
	if b.LastUsedAt == nil {
		return false
	}
	return a.LastUsedAt.Before(*b.LastUsedAt)
}

// pickStickyFailover — жёсткая липкость до ошибки; новые сессии — по кругу.
func (e *Engine) pickStickyFailover(pool *storage.Pool, available []*storage.Account, key string, ttl time.Duration, now time.Time) *storage.Account {
	if b, ok := e.sticky[key]; ok && now.Sub(b.at) < ttl {
		for _, a := range available {
			if a.ID == b.accountID {
				e.sticky[key] = stickyBinding{accountID: a.ID, at: now}
				return a
			}
		}
	}
	a := e.pickRoundRobin(pool, available)
	if a != nil {
		e.sticky[key] = stickyBinding{accountID: a.ID, at: now}
	}
	return a
}

// UnbindSession снимает привязку сессии (вызывается после отказа в sticky_failover).
func (e *Engine) UnbindSession(poolID, sessionKey string) {
	h := crypto.HashSession(sessionKey)
	key := stickyKey(poolID, h)
	e.mu.Lock()
	delete(e.sticky, key)
	e.mu.Unlock()
}

// pickRoundRobin — строгий круг: pointer = (pointer+1) % N.
func (e *Engine) pickRoundRobin(pool *storage.Pool, available []*storage.Account) *storage.Account {
	n := uint64(len(available))
	ptr := e.rrPointer[pool.ID]
	idx := ptr % n
	e.rrPointer[pool.ID] = ptr + 1
	return available[idx]
}

// pickLeastUsed — минимальное число запросов за 60 минут, затем EWMA и давность.
func (e *Engine) pickLeastUsed(available []*storage.Account, now time.Time) *storage.Account {
	sort.SliceStable(available, func(i, j int) bool {
		ai, aj := available[i], available[j]
		ci := 0
		cj := 0
		if w := e.windows[ai.ID]; w != nil {
			ci = w.minuteCount(now)
		}
		if w := e.windows[aj.ID]; w != nil {
			cj = w.minuteCount(now)
		}
		if ci != cj {
			return ci < cj
		}
		if ai.EWMATTFBMs != aj.EWMATTFBMs {
			return ai.EWMATTFBMs < aj.EWMATTFBMs
		}
		return lastUsedBefore(ai, aj)
	})
	return available[0]
}

// pickWeighted — Smooth Weighted Round Robin (алгоритм Nginx).
func (e *Engine) pickWeighted(pool *storage.Pool, available []*storage.Account) *storage.Account {
	states, ok := e.smooth[pool.ID]
	if !ok {
		states = make(map[string]int)
		e.smooth[pool.ID] = states
	}
	total := 0
	var best *storage.Account
	bestKey := ""
	for _, a := range available {
		w := a.Weight
		if w <= 0 {
			w = 1
		}
		if w > 100 {
			w = 100
		}
		cur := states[a.ID] + w
		states[a.ID] = cur
		total += w
		if best == nil || cur > states[bestKey] {
			best = a
			bestKey = a.ID
		}
	}
	if best == nil {
		return nil
	}
	states[best.ID] = states[best.ID] - total
	return best
}
