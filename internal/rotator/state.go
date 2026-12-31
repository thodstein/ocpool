package rotator

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"ocpool/internal/storage"
)

// FailureKind — классифицированная причина неуспеха запроса к upstream.
type FailureKind string

const (
	KindNone          FailureKind = ""
	KindRateLimit     FailureKind = "rate_limit"      // 429 / rate_limit / FreeUsageLimitError
	KindQuota         FailureKind = "quota"           // 402 / insufficient_quota
	KindFreeTierBlock FailureKind = "free_tier_block" // 403 FreeTierError / WAF
	KindInvalidAuth   FailureKind = "invalid_auth"    // 401 / явная auth-ошибка 403
	KindTransient     FailureKind = "transient"       // 5xx / сетевые ошибки / idle timeout
	KindProxy         FailureKind = "proxy"           // ошибка подключения к прокси
	KindClient        FailureKind = "client"          // 4xx, не связанные с ключом (400 и т.п.)
)

// FailureInfo — входные данные для классификации и перехода автомата.
type FailureInfo struct {
	Status        int
	Headers       http.Header
	Body          []byte
	Network       bool // сетевая ошибка (dial/connection reset)
	ProxyError    bool // ошибка исходящего прокси
	IdleTimeout   bool // сработал Per-Chunk Idle Timeout
	ContextCancel bool // отмена по вине клиента (не штрафуем ключ)
}

// ErrorMarkers из ТЗ п.4.2/4.3.
var (
	markersFreeTier  = []string{"FreeTierError", "free_tier_error", "FreeTierUsageError", "trains on request data"}
	markersFreeUsage = []string{"FreeUsageLimitError", "free_usage_limit"}
	// markersUsageQuota — 429 оконной квоты (free/Go usage limit): это не RPM-сигнал.
	markersUsageQuota = []string{"FreeUsageLimitError", "GoUsageLimitError", "BudgetLimitError", "usage limit reached"}
	// markersOverload — 429 от перегрузки inference-сервиса (не лимит ключа):
	// короткая transient-пауза и failover вместо RPM-штрафа.
	markersOverload = []string{"inference service is overloaded", "service is overloaded", "overloaded_error", "server is overloaded"}
	markersRate     = []string{"rate_limit_error", "rate_limit_exceeded", "RateLimitError", "too_many_requests", "requests per minute"}
	markersQuota    = []string{"insufficient_quota", "daily_limit_exceeded", "quota_exceeded", "billing_hard_limit", "out of credits"}
	markersInvalid  = []string{"invalid_api_key", "invalid_authentication", "unauthorized", "account_suspended", "invalid token", "authentication_error"}
	markersWAF      = []string{"cloudflare", "cf-mitigated", "attention required", "just a moment", "challenge"}
	markersSSEError = []string{`"type":"error"`, `"type": "error"`, "FreeUsageLimitError", "rate_limit_error", "insufficient_quota", "overloaded_error"}
)

// ClassifyFailure определяет тип отказа по статусу, заголовкам и телу.
// Тело обрезается до разумного размера вызывающим кодом; здесь поиск по подстроке.
func ClassifyFailure(f FailureInfo) FailureKind {
	if f.ContextCancel {
		return KindNone
	}
	if f.ProxyError {
		return KindProxy
	}
	body := strings.ToLower(string(f.Body))
	headerBlob := ""
	if f.Headers != nil {
		headerBlob = strings.ToLower(f.Headers.Get("Server") + " " + f.Headers.Get("CF-Ray") + " " + f.Headers.Get("Cf-Mitigated"))
	}

	switch {
	case f.Network || f.IdleTimeout:
		return KindTransient
	case f.Status == http.StatusTooManyRequests:
		// 429 «сервис перегружен» — инфраструктурная перегрузка, а не лимит ключа:
		// короткая transient-пауза (без автообучения RPM).
		if containsAny(body, markersOverload) {
			return KindTransient
		}
		return KindRateLimit
	case f.Status == http.StatusPaymentRequired:
		// 402 FREE_LIMIT (например, «Free limit reached…» у Pollinations) — короткий
		// лимит частоты, а не исчерпанная квота: rate limit с коротким backoff.
		if strings.Contains(body, "free_limit") || strings.Contains(body, "free limit reached") {
			return KindRateLimit
		}
		return KindQuota
	case f.Status == http.StatusUnauthorized:
		return KindInvalidAuth
	case f.Status == http.StatusForbidden:
		if containsAny(body, markersFreeTier) || containsAny(body, markersWAF) ||
			strings.Contains(headerBlob, "cloudflare") || strings.Contains(headerBlob, "cf-") {
			return KindFreeTierBlock
		}
		if containsAny(body, markersInvalid) {
			return KindInvalidAuth
		}
		// Неизвестный 403 не помечаем INVALID (ТЗ: защита от ложной блокировки):
		// вероятнее всего FreeTier/WAF — короткая пауза.
		return KindFreeTierBlock
	case f.Status >= 500 && f.Status <= 599:
		return KindTransient
	case f.Status == 0:
		return KindTransient
	case f.Status >= 400 && f.Status < 500:
		// Тело может уточнить семантику даже при нестандартном статусе.
		if containsAny(body, markersQuota) {
			return KindQuota
		}
		if containsAny(body, markersRate) || containsAny(body, markersFreeUsage) {
			return KindRateLimit
		}
		if containsAny(body, markersInvalid) {
			return KindInvalidAuth
		}
		if containsAny(body, markersFreeTier) {
			return KindFreeTierBlock
		}
		return KindClient
	}

	// Статус 200, но тело/SSE содержит маркеры ошибки (инспекция первого чанка).
	if containsAny(body, markersFreeUsage) || containsAny(body, markersRate) {
		return KindRateLimit
	}
	if containsAny(body, markersQuota) {
		return KindQuota
	}
	if containsAny(body, markersFreeTier) {
		return KindFreeTierBlock
	}
	return KindNone
}

// policyBlock400Markers — признаки блокировки ключа/организации в теле ответа 400
// (например, запрет обучения на данных запроса у модели).
var policyBlock400Markers = []string{"trains on request data"}

// ClassifyBadRequest классифицирует ответ 400 до отдачи его клиенту.
// По умолчанию 400 — клиентская ошибка (KindClient, ключ не штрафуется).
// Ключевым отказом (KindFreeTierBlock → короткий cooldown и failover на другой
// ключ) считается только явная блокировка политики организации. Произвольный
// текст 400 (например, «model unauthorized-free not found») НИКОГДА не должен
// переводить ключи в INVALID/cooldown.
func ClassifyBadRequest(f FailureInfo) FailureKind {
	if f.Status != http.StatusBadRequest {
		return KindClient
	}
	if containsAny(strings.ToLower(string(f.Body)), policyBlock400Markers) {
		return KindFreeTierBlock
	}
	return KindClient
}

// IsSSEErrorChunk проверяет первый SSE-чанк на маркеры ошибки (ТЗ п.18).
func IsSSEErrorChunk(chunk []byte) bool {
	s := string(chunk)
	for _, m := range markersSSEError {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func containsAny(s string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(s, strings.ToLower(m)) {
			return true
		}
	}
	return false
}

// backoffSchedule — экспоненциальный backoff для 429: 1м→5м→15м→30м→60м.
var backoffSchedule = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	60 * time.Minute,
}

// transientSchedule — короткие паузы для 5xx/сети: 30с→2м→5м.
var transientSchedule = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	5 * time.Minute,
}

// jitter добавляет ±10% случайного (детерминированного по времени) джиттера.
// Используется простой потокобезопасный источник через time, чтобы не тащить rand.
func jitter(d time.Duration, fraction float64, now time.Time) time.Duration {
	if d <= 0 {
		return d
	}
	// Псевдослучайная величина из наносекунд текущего времени.
	unit := int64(d)
	j := int64(float64(unit) * fraction)
	if j <= 0 {
		return d
	}
	delta := (now.UnixNano() % (2*j + 1)) - j
	out := unit + delta
	if out < int64(time.Second) {
		out = int64(time.Second)
	}
	return time.Duration(out)
}

// RetryAfterDuration парсит заголовок Retry-After (секунды или HTTP-дата).
func RetryAfterDuration(h http.Header, now time.Time) (time.Duration, bool) {
	if h == nil {
		return 0, false
	}
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// RateResetDuration парсит x-ratelimit-reset-requests (секунды до сброса
// либо абсолютный Unix-timestamp — поддерживаем оба варианта OpenCode-совместимо).
func RateResetDuration(h http.Header, now time.Time) time.Duration {
	if h == nil {
		return 0
	}
	v := strings.TrimSpace(h.Get("x-ratelimit-reset-requests"))
	if v == "" {
		return 0
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n <= 0 {
		return 0
	}
	// Если значение большое — это Unix-время (секунды или миллисекунды).
	if n > 1e12 { // миллисекунды
		return time.Until(time.UnixMilli(int64(n)))
	}
	if n > 1e9 { // секунды
		return time.Until(time.Unix(int64(n), 0))
	}
	return time.Duration(n * float64(time.Second))
}

// CooldownDecision — результат расчёта нового состояния и времени паузы.
type CooldownDecision struct {
	State       string
	Until       time.Time
	BackoffStep int
}

// DecideCooldown вычисляет переход автомата для отказа.
// prevStep — текущий backoff_step аккаунта; breakerFails — число подряд идущих 5xx.
func DecideCooldown(kind FailureKind, prevStep int, breakerFails int, h http.Header, now time.Time) CooldownDecision {
	switch kind {
	case KindRateLimit:
		step := prevStep
		if step < 0 {
			step = 0
		}
		if step >= len(backoffSchedule) {
			step = len(backoffSchedule) - 1
		}
		d := backoffSchedule[step]
		// Приоритет — заголовкам сервера.
		if ra, ok := RetryAfterDuration(h, now); ok && ra > 0 {
			d = ra
		} else if rr := RateResetDuration(h, now); rr > 0 && rr < 60*time.Minute {
			d = rr
		} else {
			d = jitter(d, 0.1, now)
		}
		return CooldownDecision{State: storage.StateCooldownRate, Until: now.Add(d), BackoffStep: step + 1}

	case KindQuota:
		// Пауза до 00:00 UTC + джиттер 1–5 мин, но не реже пробной проверки раз в 60 мин.
		nextMidnight := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day()+1, 0, 0, 0, 0, time.UTC)
		midnight := nextMidnight.Sub(now) + time.Duration(1+now.UnixNano()%5)*time.Minute
		probe := 60 * time.Minute
		d := midnight
		if probe < d {
			d = probe
		}
		return CooldownDecision{State: storage.StateCooldownQuota, Until: now.Add(d), BackoffStep: prevStep}

	case KindFreeTierBlock:
		d := jitter(2*time.Minute, 0.15, now)
		return CooldownDecision{State: storage.StateCooldownFreeTier, Until: now.Add(d), BackoffStep: prevStep}

	case KindProxy:
		d := jitter(20*time.Second, 0.2, now)
		return CooldownDecision{State: storage.StateCooldownProxy, Until: now.Add(d), BackoffStep: prevStep}

	case KindInvalidAuth:
		// INVALID без автоматического восстановления до вмешательства пользователя.
		return CooldownDecision{State: storage.StateInvalid, Until: time.Time{}, BackoffStep: prevStep}

	case KindTransient:
		// Circuit Breaker: 3 последовательных 5xx -> 5 минут cooldown (half-open после).
		if breakerFails >= 3 {
			return CooldownDecision{State: storage.StateCooldownTransient, Until: now.Add(5 * time.Minute), BackoffStep: prevStep}
		}
		step := prevStep
		if step < 0 {
			step = 0
		}
		if step >= len(transientSchedule) {
			step = len(transientSchedule) - 1
		}
		d := jitter(transientSchedule[step], 0.15, now)
		return CooldownDecision{State: storage.StateCooldownTransient, Until: now.Add(d), BackoffStep: step + 1}

	default:
		// Клиентская ошибка — ключ не наказывается.
		return CooldownDecision{State: storage.StateActive, Until: time.Time{}, BackoffStep: 0}
	}
}

// EffectiveRPMLimit возвращает действующий мягкий лимит RPM для аккаунта:
// индивидуальный -> дефолт пула -> автообученный -> 0 (нет локального лимита).
func EffectiveRPMLimit(a *storage.Account, pool *storage.Pool) int {
	if a.RPMSoftLimit > 0 {
		return a.RPMSoftLimit
	}
	if pool != nil && pool.RPMSoftLimitDefault > 0 {
		return pool.RPMSoftLimitDefault
	}
	if a.LearnedRPMLimit > 0 {
		return a.LearnedRPMLimit
	}
	return 0
}
