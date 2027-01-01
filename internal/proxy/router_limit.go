package proxy

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Модель-уровневые предохранители пула-маршрутизатора.
//
// У источника бывает несколько моделей с независимыми лимитами (например,
// Google AI Studio API: 15 RPM на gemini-3.5-flash-lite и отдельные квоты на
// остальные модели). Поэтому отказ одной модели (429/5xx) не должен
// останавливать весь источник: cooldown ведётся по паре «источник + модель»
// в памяти процесса, а сам источник в БД остаётся ACTIVE (с last_error для
// диагностики). Дополнительно из 429-ответа извлекается RPM-лимит модели —
// после этого запросы к ней мягко разводятся по скользящему окну в минуту,
// чтобы не упираться в лимит повторно.

// modelRateWindow — окно RPM-лимита. Переменная, а не константа: тесты
// подменяют окно, чтобы не ждать реальную минуту.
var modelRateWindow = time.Minute

// modelRate — выученный RPM-лимит модели и скользящее окно запросов к ней.
type modelRate struct {
	limit int
	times []time.Time
}

func srcModelKey(srcID, model string) string { return srcID + "\x00" + model }

// cooldownModelUntil возвращает время окончания активного cooldown пары
// «источник + модель». ok=false — паузы нет.
func (h *Handler) cooldownModelUntil(srcID, model string, now time.Time) (time.Time, bool) {
	key := srcModelKey(srcID, model)
	h.coolMu.Lock()
	defer h.coolMu.Unlock()
	until, ok := h.modelCool[key]
	if !ok {
		return time.Time{}, false
	}
	if !until.After(now) {
		delete(h.modelCool, key)
		return time.Time{}, false
	}
	return until, true
}

// setModelCooldown ставит пару «источник + модель» на паузу до until.
func (h *Handler) setModelCooldown(srcID, model string, until time.Time) {
	h.coolMu.Lock()
	h.modelCool[srcModelKey(srcID, model)] = until
	h.coolMu.Unlock()
}

// clearModelCooldown снимает паузу после успешного ответа модели.
func (h *Handler) clearModelCooldown(srcID, model string) {
	h.coolMu.Lock()
	delete(h.modelCool, srcModelKey(srcID, model))
	h.coolMu.Unlock()
}

// ClearSourceCooldowns сбрасывает cooldown всех моделей источника
// (ручной reset источника в API).
func (h *Handler) ClearSourceCooldowns(srcID string) {
	prefix := srcID + "\x00"
	h.coolMu.Lock()
	for k := range h.modelCool {
		if strings.HasPrefix(k, prefix) {
			delete(h.modelCool, k)
		}
	}
	h.coolMu.Unlock()
}

// setModelRPMLimit запоминает RPM-лимит модели, выученный из 429-ответа.
func (h *Handler) setModelRPMLimit(srcID, model string, limit int) {
	if limit <= 0 {
		return
	}
	h.coolMu.Lock()
	defer h.coolMu.Unlock()
	key := srcModelKey(srcID, model)
	r := h.modelRates[key]
	if r == nil {
		r = &modelRate{}
		h.modelRates[key] = r
	}
	r.limit = limit
}

// modelRPMLimit возвращает выученный RPM-лимит пары «источник + модель» (0 — не выучен).
func (h *Handler) modelRPMLimit(srcID, model string) int {
	h.coolMu.Lock()
	defer h.coolMu.Unlock()
	if r := h.modelRates[srcModelKey(srcID, model)]; r != nil {
		return r.limit
	}
	return 0
}

// reserveModelSlot проверяет скользящее окно RPM для пары «источник + модель»:
// если в окне есть место — слот занимается, возвращается 0; иначе возвращается
// время ожидания до освобождения самого старого слота.
func reserveModelSlot(r *modelRate, now time.Time) time.Duration {
	if r == nil || r.limit <= 0 {
		return 0
	}
	cut := now.Add(-modelRateWindow)
	i := 0
	for i < len(r.times) && !r.times[i].After(cut) {
		i++
	}
	if i > 0 {
		r.times = append(r.times[:0], r.times[i:]...)
	}
	if len(r.times) >= r.limit {
		wait := r.times[0].Add(modelRateWindow).Sub(now)
		if wait < 0 {
			wait = 0
		}
		return wait
	}
	r.times = append(r.times, now)
	return 0
}

// waitModelSlot ждёт свободный слот RPM для пары «источник + модель».
// false — клиент отменил запрос, пока шло ожидание.
func (h *Handler) waitModelSlot(ctx context.Context, srcID, model string) bool {
	key := srcModelKey(srcID, model)
	for {
		h.coolMu.Lock()
		r := h.modelRates[key]
		wait := reserveModelSlot(r, time.Now())
		h.coolMu.Unlock()
		if wait <= 0 {
			return true
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
	}
}

var (
	retryHintRe = regexp.MustCompile(`(?i)please retry in ([0-9hms.]+)`)
	quotaLineRe = regexp.MustCompile(`(?i)metric:\s*([^\s,]+),\s*limit:\s*(\d+),\s*model:\s*[^,]+,\s*description:\s*([^\n]*)`)
)

// parseRetryHint вытаскивает задержку из тела 429 Google («Please retry in 42.09s»).
func parseRetryHint(body []byte) (time.Duration, bool) {
	m := retryHintRe.FindSubmatch(body)
	if m == nil {
		return 0, false
	}
	raw := strings.Trim(strings.TrimSpace(string(m[1])), ".")
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 || d > 24*time.Hour {
		return 0, false
	}
	return d, true
}

// parseRPMLimit вытаскивает RPM-лимит модели из тела 429 Google:
//
//	«... metric: generativelanguage.googleapis.com/generate_content_free_tier_requests,
//	 limit: 15, model: gemini-3.5-flash-lite, description: Generate content requests
//	 per minute limit exceeded on Free Tier».
//
// Токен-лимиты (input_token_count) и суточные ограничения (per day) игнорируются.
func parseRPMLimit(body []byte) (int, bool) {
	for _, m := range quotaLineRe.FindAllSubmatch(body, -1) {
		metric := strings.ToLower(string(m[1]))
		desc := strings.ToLower(string(m[3]))
		if !strings.HasSuffix(metric, "_requests") {
			continue
		}
		if !strings.Contains(desc, "per minute") {
			continue
		}
		n, err := strconv.Atoi(string(m[2]))
		if err == nil && n > 0 && n <= 100000 {
			return n, true
		}
	}
	return 0, false
}
