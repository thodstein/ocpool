package rotator

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"ocpool/internal/events"
	"ocpool/internal/storage"
)

const ewmaAlpha = 0.3

// ReportSuccess фиксирует успешный ответ: EWMA TTFB, сброс breaker/cooldown trial,
// пакетные счётчики.
func (e *Engine) ReportSuccess(ctx context.Context, accountID string, ttfbMS int, promptTokens, completionTokens int) {
	now := e.now()
	e.mu.Lock()
	a, ok := e.findAccountLocked(accountID)
	wasTrial := false
	if ok {
		if ttfbMS > 0 {
			if a.EWMATTFBMs <= 0 {
				a.EWMATTFBMs = float64(ttfbMS)
			} else {
				a.EWMATTFBMs = ewmaAlpha*float64(ttfbMS) + (1-ewmaAlpha)*a.EWMATTFBMs
			}
			e.dirty[accountID] = true
		}
		if br := e.breakers[accountID]; br != nil {
			br.consecutive5xx = 0
		}
		if a.State != storage.StateActive {
			wasTrial = true
			a.State = storage.StateActive
			a.CooldownUntil = nil
			a.BackoffStep = 0
			a.LastError = nil
			a.LastHTTPStatus = nil
		}
		t := now
		a.LastUsedAt = &t
	}
	e.mu.Unlock()

	e.store.Recorder().Record(storage.RecordEvent{
		Counters: &storage.AccountCounters{
			AccountID:        accountID,
			Total:            1,
			Success:          1,
			PromptTokens:     int64(promptTokens),
			CompletionTokens: int64(completionTokens),
			LastUsed:         &now,
		},
	})

	if wasTrial {
		_ = e.store.SetAccountState(ctx, accountID, storage.StateActive, nil, 0, "", nil)
		e.publishState(accountID, storage.StateActive, nil)
	}
}

// isQuotaStyleRateLimit сообщает, что 429 вызван оконной квотой (usage/quota),
// а не превышением частоты запросов: длинный Retry-After (> 1 минуты) или
// маркеры FreeUsageLimitError/GoUsageLimitError в теле. Такие 429 не должны
// обучать RPM-лимит, иначе ключ получает искусственную паузу после каждого запроса.
func isQuotaStyleRateLimit(fi FailureInfo, now time.Time) bool {
	if ra, ok := RetryAfterDuration(fi.Headers, now); ok && ra > time.Minute {
		return true
	}
	return containsAny(strings.ToLower(string(fi.Body)), markersUsageQuota)
}

// ReportFailure классифицирует отказ, двигает конечный автомат и возвращает вид отказа.
func (e *Engine) ReportFailure(ctx context.Context, accountID string, fi FailureInfo) FailureKind {
	kind := ClassifyFailure(fi)
	if kind == KindNone {
		return kind
	}
	now := e.now()

	e.mu.Lock()
	a, _ := e.findAccountLocked(accountID)
	prevStep := 0
	if a != nil {
		prevStep = a.BackoffStep
	}
	br := e.breakers[accountID]
	if br == nil {
		br = &breakerState{}
		e.breakers[accountID] = br
	}
	if kind == KindTransient && fi.Status >= 500 {
		br.consecutive5xx++
	} else if kind != KindTransient {
		br.consecutive5xx = 0
	}
	breakerFails := br.consecutive5xx

	// Автообучение RPM: если 429 пришёл после K запросов в текущем окне —
	// безопасный лимит = K-1 (ТЗ п.4.4.25). Оконные квоты (FreeUsageLimitError
	// и подобные, Retry-After больше минуты) не являются RPM-сигналом.
	if kind == KindRateLimit && !isQuotaStyleRateLimit(fi, now) {
		if w := e.windows[accountID]; w != nil {
			k := w.count(now, 60*time.Second)
			if k > 0 {
				learned := k - 1
				if learned < 1 {
					learned = 1
				}
				if a != nil && (a.LearnedRPMLimit == 0 || learned < a.LearnedRPMLimit) {
					a.LearnedRPMLimit = learned
					e.dirty[accountID] = true
				}
			}
		}
	}

	dec := DecideCooldown(kind, prevStep, breakerFails, fi.Headers, now)
	var until *time.Time
	if !dec.Until.IsZero() {
		u := dec.Until
		until = &u
	}
	safeMsg := safeErrorMessage(fi)
	status := fi.Status
	if a != nil {
		a.State = dec.State
		a.CooldownUntil = until
		a.BackoffStep = dec.BackoffStep
		if safeMsg != "" {
			a.LastError = &safeMsg
		}
		if status > 0 {
			a.LastHTTPStatus = &status
		}
	}
	e.mu.Unlock()

	_ = e.store.SetAccountState(ctx, accountID, dec.State, until, dec.BackoffStep, safeMsg, statusPtr(status))
	e.metrics.CooldownTransitions.Add(1)
	e.publishState(accountID, dec.State, until)

	// INVALID — единственный случай для Toast (ТЗ: однократное уведомление).
	if kind == KindInvalidAuth && e.hub != nil {
		label := accountID
		if a != nil {
			label = a.Label
		}
		e.hub.Publish(events.TypeNotification, map[string]any{
			"level":      "error",
			"kind":       "account_invalid",
			"account_id": accountID,
			"label":      label,
			"message":    "Ключ " + label + " отклонён (401/авторизация). Проверьте ключ в разделе «Аккаунты».",
		})
	}
	return kind
}

func statusPtr(status int) *int {
	if status <= 0 {
		return nil
	}
	return &status
}

func (e *Engine) publishState(accountID, state string, until *time.Time) {
	if e.hub == nil {
		return
	}
	e.hub.Publish(events.TypeState, map[string]any{
		"account_id": accountID,
		"state":      state,
		"until":      until,
	})
}

// ObserveRateHeaders обновляет данные серверных rate-limit заголовков и
// упреждающе ставит ключ на паузу при remaining == 0.
func (e *Engine) ObserveRateHeaders(accountID string, h http.Header) {
	if h == nil {
		return
	}
	limitStr := h.Get("x-ratelimit-limit-requests")
	remainStr := h.Get("x-ratelimit-remaining-requests")
	resetD := RateResetDuration(h, e.now())

	e.mu.Lock()
	defer e.mu.Unlock()
	ri := e.rate[accountID]
	if ri == nil {
		ri = &rateInfo{}
		e.rate[accountID] = ri
	}
	ri.UpdatedAt = e.now()
	if limitStr != "" {
		if n := parseIntHeader(limitStr); n > 0 {
			ri.LimitRequests = n
			if a, ok := e.findAccountLocked(accountID); ok && a.LearnedRPMLimit == 0 {
				// Сервер сообщил жёсткий лимит — используем его как автообученный.
				a.LearnedRPMLimit = int(n)
				e.dirty[accountID] = true
			}
		}
	}
	if resetD > 0 {
		ri.ResetRequests = e.now().Add(resetD)
	}
	if remainStr != "" {
		n := parseIntHeader(remainStr)
		ri.RemainingRequests = n
		if n == 0 {
			if a, ok := e.findAccountLocked(accountID); ok {
				w := e.windows[accountID]
				if w == nil {
					w = &slidingWindow{}
					e.windows[accountID] = w
				}
				e.markSoftPausedLocked(a, nil, w, e.now())
			}
		}
	}
}

func parseIntHeader(v string) int64 {
	v = strings.TrimSpace(v)
	var n int64
	for _, r := range v {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int64(r-'0')
	}
	return n
}

// ClearSoftCooldowns снимает ложные cooldown-состояния после выхода Windows из сна
// (COOLDOWN_TRANSIENT / COOLDOWN_PROXY), возвращая ключи в ACTIVE.
func (e *Engine) ClearSoftCooldowns(ctx context.Context) int {
	e.mu.Lock()
	type reset struct {
		id string
	}
	var resets []reset
	for _, pe := range e.cache {
		for _, a := range pe.accounts {
			if a.State == storage.StateCooldownTransient || a.State == storage.StateCooldownProxy {
				a.State = storage.StateActive
				a.CooldownUntil = nil
				a.BackoffStep = 0
				a.LastError = nil
				a.LastHTTPStatus = nil
				if br := e.breakers[a.ID]; br != nil {
					br.consecutive5xx = 0
				}
				resets = append(resets, reset{id: a.ID})
			}
		}
	}
	e.mu.Unlock()
	for _, r := range resets {
		_ = e.store.SetAccountState(ctx, r.id, storage.StateActive, nil, 0, "", nil)
		e.publishState(r.id, storage.StateActive, nil)
	}
	if len(resets) > 0 {
		e.Invalidate("")
	}
	return len(resets)
}

// safeErrorMessage извлекает короткое сообщение об ошибке без секретов.
func safeErrorMessage(fi FailureInfo) string {
	msg := ""
	if len(fi.Body) > 0 {
		body := string(fi.Body)
		if m := gjson.Get(body, "error.message"); m.Exists() {
			msg = m.String()
		} else if m := gjson.Get(body, "message"); m.Exists() {
			msg = m.String()
		}
	}
	if msg == "" {
		switch {
		case fi.ProxyError:
			msg = "ошибка подключения к исходящему прокси"
		case fi.IdleTimeout:
			msg = "таймаут простоя SSE-стрима"
		case fi.Network:
			msg = "сетевая ошибка соединения с upstream"
		case fi.Status > 0:
			msg = http.StatusText(fi.Status)
		default:
			msg = "неизвестная ошибка upstream"
		}
	}
	msg = strings.TrimSpace(msg)
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	return msg
}
