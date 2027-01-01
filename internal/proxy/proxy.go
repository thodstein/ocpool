// Package proxy — data plane OCPool: HTTP/SSE/WebSocket прокси OpenAI,
// Anthropic и Responses API с прозрачным Pre-Stream Failover, инспекцией
// первого SSE-чанка, Per-Chunk Idle Timeout, OOM Guard, dual-auth и
// HMAC-изоляцией сессий.
package proxy

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"ocpool/internal/events"
	"ocpool/internal/netstack"
	"ocpool/internal/rotator"
	"ocpool/internal/storage"
)

// Параметры по умолчанию.
const (
	DefaultStreamIdleTimeout = 120 * time.Second
	modelsCacheTTL           = 15 * time.Minute
)

// ProxyURLResolver возвращает URL локального прокси для аккаунта
// (нативный proxy URI либо локальный inbound sing-box).
type ProxyURLResolver func(ctx context.Context, acc *storage.Account) (proxyURL string, node *storage.ProxyNode, err error)

// Options — зависимости Handler.
type Options struct {
	Store        *storage.Store
	Engine       *rotator.Engine
	Net          *netstack.Manager
	Hub          *events.Hub
	Log          *slog.Logger
	LocalToken   string
	DualAuth     bool
	StreamIdle   time.Duration
	ResolveProxy ProxyURLResolver
	HedgeEnabled bool
	HedgeDelay   time.Duration
}

// Handler реализует data plane.
type Handler struct {
	store  *storage.Store
	engine *rotator.Engine
	net    *netstack.Manager
	hub    *events.Hub
	log    *slog.Logger

	tokenMu sync.RWMutex
	token   string

	dualAuth bool
	idle     time.Duration
	guard    *bodyGuard
	resolve  ProxyURLResolver

	hedgeEnabled bool
	hedgeDelay   time.Duration

	modelsMu    sync.Mutex
	modelsCache map[string]*modelsCacheEntry

	// Модель-уровневые cooldown и выученные RPM-лимиты источников роутера
	// (см. router_limit.go). Ключ — «sourceID\x00clientModel».
	coolMu     sync.Mutex
	modelCool  map[string]time.Time
	modelRates map[string]*modelRate
}

type modelsCacheEntry struct {
	status      int
	contentType string
	body        []byte
	at          time.Time
}

// New создаёт Handler.
func New(opts Options) *Handler {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	idle := opts.StreamIdle
	if idle <= 0 {
		idle = DefaultStreamIdleTimeout
	}
	h := &Handler{
		store:        opts.Store,
		engine:       opts.Engine,
		net:          opts.Net,
		hub:          opts.Hub,
		log:          opts.Log,
		token:        opts.LocalToken,
		dualAuth:     opts.DualAuth,
		idle:         idle,
		guard:        newBodyGuard(defaultPerRequestLimit, defaultGlobalLimit),
		resolve:      opts.ResolveProxy,
		hedgeEnabled: opts.HedgeEnabled,
		hedgeDelay:   opts.HedgeDelay,
		modelsCache:  make(map[string]*modelsCacheEntry),
		modelCool:    make(map[string]time.Time),
		modelRates:   make(map[string]*modelRate),
	}
	if h.hedgeDelay <= 0 {
		h.hedgeDelay = 4 * time.Second
	}
	if h.resolve == nil {
		h.resolve = h.defaultResolveProxy
	}
	// Выученные RPM-лимиты моделей источников переживают перезапуск OCPool.
	h.loadModelRates()
	return h
}

// SetToken обновляет локальный токен (после смены настроек).
func (h *Handler) SetToken(t string) {
	h.tokenMu.Lock()
	h.token = t
	h.tokenMu.Unlock()
}

// SetDualAuth переключает dual_auth_headers.
func (h *Handler) SetDualAuth(v bool) { h.dualAuth = v }

// SetHedge переключает турбо-дубль и задержку.
func (h *Handler) SetHedge(enabled bool, delay time.Duration) {
	h.hedgeEnabled = enabled
	if delay > 0 {
		h.hedgeDelay = delay
	}
}

// HealthResponse — ответ /health.
type HealthResponse struct {
	Status         string `json:"status"`
	ActiveAccounts int    `json:"active_accounts"`
	TotalAccounts  int    `json:"total_accounts"`
	CurrentRPM     int    `json:"current_rpm"`
}

// ServeHTTP маршрутизирует data-plane запросы.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	if path == "/health" || path == "/healthz" {
		h.handleHealth(w, r)
		return
	}

	poolID, suffix, ok := parseDataPath(path)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"message": "unknown data-plane path: " + path, "type": "not_found"},
		})
		return
	}

	// Локальная авторизация (кроме health).
	if !h.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": map[string]any{"message": "invalid or missing local proxy token", "type": "unauthorized"},
		})
		return
	}

	h.proxyRequest(w, r, poolID, suffix)
}

// parseDataPath разбирает /pool/{pool}/v1/<suffix> и /v1/<suffix>.
func parseDataPath(path string) (poolID, suffix string, ok bool) {
	clean := strings.TrimPrefix(path, "/")
	parts := strings.SplitN(clean, "/", 4)
	// /v1/...
	if len(parts) >= 1 && parts[0] == "v1" {
		suffix := ""
		if len(parts) >= 2 {
			suffix = "/" + strings.Join(parts[1:], "/")
		}
		return "", suffix, true
	}
	// /pool/{pool}/v1/...
	if len(parts) >= 2 && parts[0] == "pool" {
		pool := parts[1]
		rest := strings.Join(parts[2:], "/")
		// rest начинается с v1/...
		if rest == "v1" || strings.HasPrefix(rest, "v1/") {
			suffix := strings.TrimPrefix(rest, "v1")
			if suffix == "" {
				suffix = "/"
			} else if !strings.HasPrefix(suffix, "/") {
				suffix = "/" + suffix
			}
			return pool, suffix, true
		}
		// Допускаем /pool/{pool}/<suffix> без v1.
		return pool, "/" + rest, true
	}
	return "", "", false
}

func (h *Handler) authorized(r *http.Request) bool {
	h.tokenMu.RLock()
	token := h.token
	h.tokenMu.RUnlock()
	if token == "" {
		// Токен ещё не задан (первый запуск) — разрешаем только с loopback.
		return isLoopback(r)
	}
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		if strings.TrimPrefix(auth, "Bearer ") == token {
			return true
		}
	}
	if k := r.Header.Get("X-Api-Key"); k == token {
		return true
	}
	return false
}

func isLoopback(r *http.Request) bool {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host == "127.0.0.1" || host == "[::1]" || host == "::1" || host == "localhost"
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	resp := HealthResponse{Status: "ok"}
	if pools, err := h.store.ListPools(ctx); err == nil {
		for _, p := range pools {
			accs, err := h.store.ListAccounts(ctx, p.ID)
			if err != nil {
				continue
			}
			for _, a := range accs {
				resp.TotalAccounts++
				if a.State == storage.StateActive || a.State == storage.StateSoftRPM {
					resp.ActiveAccounts++
				}
			}
		}
	}
	resp.CurrentRPM = h.engine.PoolCurrentRPM("")
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// defaultResolveProxy — резолвер на основе БД.
func (h *Handler) defaultResolveProxy(ctx context.Context, acc *storage.Account) (string, *storage.ProxyNode, error) {
	return ResolveProxyURL(ctx, h.store, acc)
}

// ResolveProxyURL — общая логика резолва: нативные схемы идут как есть,
// sidecar-схемы направляются на локальный mixed-inbound по local_port.
func ResolveProxyURL(ctx context.Context, st *storage.Store, acc *storage.Account) (string, *storage.ProxyNode, error) {
	if acc.ProxyID == nil || *acc.ProxyID == "" {
		return "", nil, nil
	}
	node, err := st.GetProxy(ctx, *acc.ProxyID)
	if err != nil {
		return "", nil, err
	}
	switch node.Protocol {
	case "direct", "":
		return "", node, nil
	case "http", "https", "socks5", "socks5h":
		return node.URI, node, nil
	default:
		// vless/vmess/trojan/ss/hy2/tuic/wg/awg/masque — управляемый sidecar.
		if node.LocalPort != nil && *node.LocalPort > 0 {
			return "http://127.0.0.1:" + itoa(*node.LocalPort), node, nil
		}
		return "", node, &SidecarNotReadyError{Protocol: node.Protocol}
	}
}

// SidecarNotReadyError означает, что sidecar-прокси ещё не поднят/не имеет порта.
type SidecarNotReadyError struct{ Protocol string }

func (e *SidecarNotReadyError) Error() string {
	return "прокси " + e.Protocol + " требует запущенный sing-box с выделенным локальным портом"
}

type sidecarNotReadyError struct{ protocol string }

func (e *sidecarNotReadyError) Error() string {
	return "прокси " + e.protocol + " требует запущенный sing-box с выделенным локальным портом"
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b [12]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		b[pos] = '-'
	}
	return string(b[pos:])
}
