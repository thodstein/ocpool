package rotator

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/storage"
)

// Ошибки выбора ключа.
var (
	ErrNoAccounts   = errors.New("в пуле нет аккаунтов")
	ErrNoHealthyKey = errors.New("нет доступных здоровых ключей")
	ErrPoolNotFound = errors.New("пул не найден")
	ErrPoolDisabled = errors.New("пул отключён")
	ErrExhausted    = errors.New("все ключи пула истощены")
)

const (
	cacheTTL          = 3 * time.Second
	metricsFlushEvery = 2 * time.Second
	selectPollEvery   = 150 * time.Millisecond
)

// SelectRequest — вход выбора ключа для запроса.
type SelectRequest struct {
	PoolID               string
	SessionKey           string // сырой x-opencode-session или синтетический фингерпринт
	Model                string
	Exclude              map[string]bool // ключи, уже использованные в этой попытке
	PreferDifferentProxy string          // ID аккаунта, от прокси которого желательно отличаться (hedge)
}

// Selection — результат выбора.
type Selection struct {
	Pool        *storage.Pool
	Account     *storage.Account
	SessionID   string
	SessionHash string
}

// breakerState — состояние Circuit Breaker по аккаунту (в памяти).
type breakerState struct {
	consecutive5xx int
}

// rateInfo — последние заголовки rate-limit аккаунта.
type rateInfo struct {
	LimitRequests     int64
	RemainingRequests int64
	ResetRequests     time.Time
	UpdatedAt         time.Time
}

type stickyBinding struct {
	accountID string
	at        time.Time
}

type poolCache struct {
	pool     *storage.Pool
	accounts []*storage.Account
	fetched  time.Time
}

// Engine — потокобезопасный движок ротации.
type Engine struct {
	store *storage.Store
	hub   *events.Hub
	log   *slog.Logger
	now   func() time.Time

	mu sync.Mutex

	salt string

	cache         map[string]*poolCache
	defaultPoolID string

	windows   map[string]*slidingWindow
	inflight  map[string]int
	rrPointer map[string]uint64
	smooth    map[string]map[string]int
	sticky    map[string]stickyBinding
	breakers  map[string]*breakerState
	rate      map[string]*rateInfo
	dirty     map[string]bool
	proxyOf   map[string]*string // аккаунт -> proxy_id (для hedge)

	metrics Metrics

	stop chan struct{}
	wg   sync.WaitGroup
}

// NewEngine создаёт движок, загружает/создаёт session-salt и запускает фоновые задачи.
func NewEngine(ctx context.Context, st *storage.Store, hub *events.Hub, log *slog.Logger) (*Engine, error) {
	if log == nil {
		log = slog.Default()
	}
	salt, err := st.GetSetting(ctx, storage.SettingSessionSalt, "")
	if err != nil {
		return nil, err
	}
	if salt == "" {
		salt, err = crypto.RandomToken(32)
		if err != nil {
			return nil, err
		}
		if err := st.SetSetting(ctx, storage.SettingSessionSalt, salt); err != nil {
			return nil, err
		}
	}
	e := &Engine{
		store:     st,
		hub:       hub,
		log:       log,
		now:       time.Now,
		salt:      salt,
		cache:     make(map[string]*poolCache),
		windows:   make(map[string]*slidingWindow),
		inflight:  make(map[string]int),
		rrPointer: make(map[string]uint64),
		smooth:    make(map[string]map[string]int),
		sticky:    make(map[string]stickyBinding),
		breakers:  make(map[string]*breakerState),
		rate:      make(map[string]*rateInfo),
		dirty:     make(map[string]bool),
		proxyOf:   make(map[string]*string),
		stop:      make(chan struct{}),
	}
	e.wg.Add(1)
	go e.metricsLoop()
	return e, nil
}

// Metrics возвращает указатель на счётчики (для API).
func (e *Engine) Metrics() *Metrics { return &e.metrics }

// Salt возвращает текущую соль сессий (для диагностики/тестов).
func (e *Engine) Salt() string { return e.salt }

// SetClock подменяет часы (только для тестов).
func (e *Engine) SetClock(fn func() time.Time) {
	e.mu.Lock()
	e.now = fn
	e.mu.Unlock()
}

// Invalidate сбрасывает кэш пула (после мутаций через API).
func (e *Engine) Invalidate(poolID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if poolID == "" {
		e.cache = make(map[string]*poolCache)
		return
	}
	delete(e.cache, poolID)
}

// ResetAccountRuntime сбрасывает в памяти автообученный RPM-лимит аккаунта.
// Вызывается перед ручным сбросом cooldown, чтобы отложенный flush метрик
// (dirty) не вернул старое значение learned_rpm_limit обратно в БД.
func (e *Engine) ResetAccountRuntime(accountID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if a, ok := e.findAccountLocked(accountID); ok {
		a.LearnedRPMLimit = 0
	}
}

// Close останавливает фоновые горутины.
func (e *Engine) Close() {
	select {
	case <-e.stop:
	default:
		close(e.stop)
	}
	e.wg.Wait()
}

func (e *Engine) metricsLoop() {
	defer e.wg.Done()
	t := time.NewTicker(metricsFlushEvery)
	defer t.Stop()
	for {
		select {
		case <-e.stop:
			e.flushDirtyMetrics(context.Background())
			return
		case <-t.C:
			e.flushDirtyMetrics(context.Background())
		}
	}
}

func (e *Engine) flushDirtyMetrics(ctx context.Context) {
	e.mu.Lock()
	ids := make([]string, 0, len(e.dirty))
	for id := range e.dirty {
		ids = append(ids, id)
	}
	type mv struct {
		ewma    float64
		learned int
	}
	vals := make(map[string]mv, len(ids))
	for _, id := range ids {
		if pc, ok := e.findAccountLocked(id); ok {
			vals[id] = mv{ewma: pc.EWMATTFBMs, learned: pc.LearnedRPMLimit}
		}
		delete(e.dirty, id)
	}
	e.mu.Unlock()
	for id, v := range vals {
		if err := e.store.SetAccountMetrics(ctx, id, v.ewma, v.learned); err != nil {
			e.log.Debug("flush metrics", "account", id, "err", err)
		}
	}
}

// findAccountLocked ищет аккаунт в кэше (вызывается под e.mu).
func (e *Engine) findAccountLocked(id string) (*storage.Account, bool) {
	for _, pe := range e.cache {
		for _, a := range pe.accounts {
			if a.ID == id {
				return a, true
			}
		}
	}
	return nil, false
}

// ensurePool возвращает кэш пула, при необходимости загружая из БД.
func (e *Engine) ensurePool(ctx context.Context, poolID string) (*poolCache, error) {
	e.mu.Lock()
	if poolID == "" {
		poolID = e.defaultPoolID
	}
	if pe, ok := e.cache[poolID]; ok && e.now().Sub(pe.fetched) < cacheTTL {
		e.mu.Unlock()
		return pe, nil
	}
	e.mu.Unlock()

	pool, err := e.resolvePool(ctx, poolID)
	if err != nil {
		return nil, err
	}
	accounts, err := e.store.ListActiveForRotation(ctx, pool.ID)
	if err != nil {
		return nil, err
	}
	pe := &poolCache{pool: pool, accounts: accounts, fetched: e.now()}

	e.mu.Lock()
	e.cache[pool.ID] = pe
	if pool.IsDefault {
		e.defaultPoolID = pool.ID
	}
	// Прогреваем runtime-карты для новых аккаунтов.
	for _, a := range accounts {
		if _, ok := e.windows[a.ID]; !ok {
			e.windows[a.ID] = &slidingWindow{}
		}
		e.proxyOf[a.ID] = a.ProxyID
	}
	e.mu.Unlock()
	return pe, nil
}

// resolvePool находит пул по ID или пул по умолчанию.
// Явно указанный отключённый пул (enabled=false) не обслуживается.
func (e *Engine) resolvePool(ctx context.Context, poolID string) (*storage.Pool, error) {
	if poolID != "" {
		p, err := e.store.GetPool(ctx, poolID)
		if err == nil {
			if !p.Enabled {
				return nil, ErrPoolDisabled
			}
			return p, nil
		}
		if !errors.Is(err, storage.ErrNotFound) {
			return nil, err
		}
	}
	p, err := e.store.GetDefaultPool(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return nil, ErrPoolNotFound
		}
		return nil, err
	}
	return p, nil
}

// Select выбирает ключ с ожиданием освобождения слота и cross-pool fallback.
//   - Если ключи здоровы, но временно исчерпана ёмкость (in-flight/RPM) —
//     ждём освобождения до max_wait_exhausted_sec, опрашивая окно.
//   - Если все ключи в жёстком cooldown/INVALID — сразу пробуем fallback-пул.
func (e *Engine) Select(ctx context.Context, req SelectRequest) (*Selection, error) {
	pe, err := e.ensurePool(ctx, req.PoolID)
	if err != nil {
		return nil, err
	}

	maxWait := time.Duration(pe.pool.MaxWaitExhaustedSec) * time.Second
	if maxWait <= 0 {
		maxWait = 15 * time.Second
	}
	deadline := e.now().Add(maxWait)
	fallbackTried := false

	tryFallback := func(reason string) (*Selection, bool) {
		fbID := ""
		if pe.pool.FallbackPoolID != nil {
			fbID = *pe.pool.FallbackPoolID
		}
		if fbID == "" || fallbackTried {
			return nil, false
		}
		fallbackTried = true
		fb, err := e.ensurePool(ctx, fbID)
		if err != nil {
			return nil, false
		}
		e.mu.Lock()
		fsel, _ := e.pickLocked(fb, req)
		e.mu.Unlock()
		if fsel != nil {
			e.log.Info("cross-pool fallback", "from", pe.pool.ID, "to", fbID, "reason", reason)
			e.publishSwitch("cross_pool_fallback_"+reason, pe.pool.ID, fbID, req.SessionKey)
			return fsel, true
		}
		return nil, false
	}

	for {
		e.mu.Lock()
		sel, capacityBlocked := e.pickLocked(pe, req)
		e.mu.Unlock()
		if sel != nil {
			return sel, nil
		}

		// Жёсткое истощение (cooldown/INVALID/DRAINING): не ждём.
		if !capacityBlocked {
			if fsel, ok := tryFallback("hard"); ok {
				return fsel, nil
			}
			return nil, ErrNoHealthyKey
		}

		// Ёмкость временно исчерпана — ждём слот.
		if !e.now().Before(deadline) {
			if fsel, ok := tryFallback("exhausted"); ok {
				return fsel, nil
			}
			return nil, ErrExhausted
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(selectPollEvery):
		}
		// Обновляем кэш (состояния/окна могли измениться).
		e.Invalidate(pe.pool.ID)
		pe, err = e.ensurePool(ctx, pe.pool.ID)
		if err != nil {
			return nil, err
		}
	}
}

// Release уменьшает счётчик in-flight после завершения запроса.
func (e *Engine) Release(accountID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if n := e.inflight[accountID]; n > 0 {
		e.inflight[accountID] = n - 1
	}
}

// publishSwitch публикует событие переключения для SSE.
func (e *Engine) publishSwitch(kind, fromID, toID, session string) {
	if e.hub == nil {
		return
	}
	e.hub.Publish(events.TypeSwitch, map[string]any{
		"kind":    kind,
		"from":    fromID,
		"to":      toID,
		"session": crypto.HashSession(session),
		"at":      time.Now().UTC().Format(time.RFC3339),
	})
}

// AccountRuntime — runtime-метрики аккаунта для API.
type AccountRuntime struct {
	InFlight       int        `json:"in_flight"`
	WindowRequests int        `json:"window_requests"`
	HourRequests   int        `json:"hour_requests"`
	CooldownRemain int64      `json:"cooldown_remaining_sec"`
	ServerRemain   int64      `json:"server_remaining,omitempty"`
	ServerReset    *time.Time `json:"server_reset,omitempty"`
}

// RuntimeSnapshot возвращает runtime-состояние всех аккаунтов.
func (e *Engine) RuntimeSnapshot() map[string]AccountRuntime {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	out := make(map[string]AccountRuntime, len(e.windows))
	for id, w := range e.windows {
		rt := AccountRuntime{
			InFlight:       e.inflight[id],
			WindowRequests: w.count(now, 60*time.Second),
			HourRequests:   w.minuteCount(now),
		}
		if a, ok := e.findAccountLocked(id); ok && a.CooldownUntil != nil {
			if d := a.CooldownUntil.Sub(now); d > 0 {
				rt.CooldownRemain = int64(d.Seconds())
			}
		}
		if ri, ok := e.rate[id]; ok {
			rt.ServerRemain = ri.RemainingRequests
			if !ri.ResetRequests.IsZero() {
				t := ri.ResetRequests
				rt.ServerReset = &t
			}
		}
		out[id] = rt
	}
	return out
}

// PoolCurrentRPM возвращает суммарное число запросов пула за 60 секунд.
func (e *Engine) PoolCurrentRPM(poolID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	total := 0
	for _, pe := range e.cache {
		if poolID != "" && pe.pool.ID != poolID {
			continue
		}
		for _, a := range pe.accounts {
			if w, ok := e.windows[a.ID]; ok {
				total += w.count(now, 60*time.Second)
			}
		}
	}
	return total
}
