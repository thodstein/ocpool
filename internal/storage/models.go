// Package storage — слой персистентности OCPool на pure-Go SQLite
// (modernc.org/sqlite, без CGO). Содержит схему БД, репозитории CRUD
// и асинхронный batch-writer для логов и счётчиков.
package storage

import "time"

// Состояния конечного автомата аккаунта (ТЗ п.4.3).
const (
	StateActive            = "ACTIVE"
	StateSoftRPM           = "SOFT_RPM_PAUSED"
	StateCooldownRate      = "COOLDOWN_RATE_LIMIT"
	StateCooldownQuota     = "COOLDOWN_QUOTA"
	StateCooldownFreeTier  = "COOLDOWN_FREE_TIER_BLOCK"
	StateCooldownTransient = "COOLDOWN_TRANSIENT"
	StateCooldownProxy     = "COOLDOWN_PROXY"
	StateDraining          = "DRAINING"
	StateInvalid           = "INVALID"
	StateDisabled          = "DISABLED"
)

// Стратегии ротации.
const (
	StrategyBurstSticky    = "burst_sticky"
	StrategyStickyFailover = "sticky_failover"
	StrategyRoundRobin     = "strict_round_robin"
	StrategyLeastUsed      = "least_used"
	StrategyWeightedCycle  = "weighted_cycle"
)

// Pool — пул апстримов (go, zen, пользовательский).
type Pool struct {
	ID                  string    `json:"id"`
	Name                string    `json:"name"`
	UpstreamBaseURL     string    `json:"upstream_base_url"`
	ProviderID          string    `json:"provider_id"`
	Strategy            string    `json:"strategy"`
	StickyTTLsec        int       `json:"sticky_ttl_sec"`
	MaxConcurrentPerKey int       `json:"max_concurrent_per_key"`
	MaxWaitExhaustedSec int       `json:"max_wait_exhausted_sec"`
	RPMSoftLimitDefault int       `json:"rpm_soft_limit_default"`
	FreeOnly            bool      `json:"free_only"`
	HedgeEnabled        bool      `json:"hedge_enabled"`
	HedgeDelayMs        int       `json:"hedge_delay_ms"`
	PrewarmConnections  bool      `json:"prewarm_connections"`
	FallbackPoolID      *string   `json:"fallback_pool_id,omitempty"`
	IsDefault           bool      `json:"is_default"`
	Enabled             bool      `json:"enabled"`
	CreatedAt           time.Time `json:"created_at"`
}

// ProxyNode — прокси-узел (нативный или управляемый sing-box).
type ProxyNode struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Protocol       string     `json:"protocol"`
	URIEnc         []byte     `json:"-"`
	URI            string     `json:"-"`                    // только в памяти после расшифровки
	URIMasked      string     `json:"uri_masked,omitempty"` // безопасное представление для API/UI
	LocalPort      *int       `json:"local_port,omitempty"`
	ExternalIP     *string    `json:"external_ip,omitempty"`
	CountryCode    *string    `json:"country_code,omitempty"`
	LatencyMs      *int       `json:"latency_ms,omitempty"`
	Status         string     `json:"status"`
	SubscriptionID *string    `json:"subscription_id,omitempty"`
	LastCheckedAt  *time.Time `json:"last_checked_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// Account — аккаунт / API-ключ пула.
type Account struct {
	ID                 string     `json:"id"`
	PoolID             string     `json:"pool_id"`
	Label              string     `json:"label"`
	APIKeyEnc          []byte     `json:"-"`
	APIKey             string     `json:"-"` // только в памяти после расшифровки; никогда не сериализуется
	APIKeyMask         string     `json:"api_key_mask"`
	APIKeyHash         string     `json:"api_key_hash"`
	ProxyID            *string    `json:"proxy_id,omitempty"`
	ProxyMode          string     `json:"proxy_mode"`
	Weight             int        `json:"weight"`
	RPMSoftLimit       int        `json:"rpm_soft_limit"`
	LearnedRPMLimit    int        `json:"learned_rpm_limit"`
	EWMATTFBMs         float64    `json:"ewma_ttfb_ms"`
	State              string     `json:"state"`
	CooldownUntil      *time.Time `json:"cooldown_until,omitempty"`
	BackoffStep        int        `json:"backoff_step"`
	LastError          *string    `json:"last_error,omitempty"`
	LastHTTPStatus     *int       `json:"last_http_status,omitempty"`
	TotalRequests      int64      `json:"total_requests"`
	SuccessRequests    int64      `json:"success_requests"`
	FailedRequests     int64      `json:"failed_requests"`
	TotalPromptTokens  int64      `json:"total_prompt_tokens"`
	TotalCompletionTok int64      `json:"total_completion_tokens"`
	LastUsedAt         *time.Time `json:"last_used_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`

	// Вычисляемые поля (не в БД).
	InFlight       int   `json:"in_flight,omitempty"`
	WindowRequests int   `json:"window_requests,omitempty"`
	CooldownRemain int64 `json:"cooldown_remaining_sec,omitempty"`
}

// RequestLog — запись журнала запросов.
type RequestLog struct {
	ID               int64     `json:"id"`
	Timestamp        time.Time `json:"timestamp"`
	PoolID           string    `json:"pool_id"`
	SessionHash      *string   `json:"session_hash,omitempty"`
	AccountID        *string   `json:"account_id,omitempty"`
	AccountLabel     *string   `json:"account_label,omitempty"`
	ProxyID          *string   `json:"proxy_id,omitempty"`
	ExternalIP       *string   `json:"external_ip,omitempty"`
	Model            *string   `json:"model,omitempty"`
	Endpoint         *string   `json:"endpoint,omitempty"`
	HTTPStatus       int       `json:"http_status"`
	Retries          int       `json:"retries"`
	Hedged           bool      `json:"hedged"`
	TTFBMs           *int      `json:"ttfb_ms,omitempty"`
	TotalMs          *int      `json:"total_ms,omitempty"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	ErrorReason      *string   `json:"error_reason,omitempty"`
}

// Setting — пара ключ-значение.
type Setting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// ProxySubscription — подписка на список прокси.
type ProxySubscription struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	URLEnc          []byte     `json:"-"`
	URL             string     `json:"url,omitempty"`
	AutoUpdateHours int        `json:"auto_update_hours"`
	LastUpdatedAt   *time.Time `json:"last_updated_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// DashboardStats — агрегированная сводка для API/дашборда.
type DashboardStats struct {
	ActiveAccounts   int              `json:"active_accounts"`
	TotalAccounts    int              `json:"total_accounts"`
	DrainingAccounts int              `json:"draining_accounts"`
	CooldownAccounts int              `json:"cooldown_accounts"`
	CurrentRPM       int              `json:"current_rpm"`
	RPM24h           int64            `json:"rpm_24h"`
	Requests24h      int64            `json:"requests_24h"`
	MedianTTFBMs     float64          `json:"median_ttfb_ms"`
	AvgTTFBMs        float64          `json:"avg_ttfb_ms"`
	Saved429         int64            `json:"saved_429"`
	FailoverRescues  int64            `json:"failover_rescues"`
	TotalTokens24h   int64            `json:"total_tokens_24h"`
	Pools            []PoolDashboard  `json:"pools"`
	Singbox          SingboxDashboard `json:"singbox"`
	Version          string           `json:"version"`
	UptimeSec        int64            `json:"uptime_sec"`
}

// PoolDashboard — метрики по одному пулу.
type PoolDashboard struct {
	PoolID         string  `json:"pool_id"`
	Name           string  `json:"name"`
	Strategy       string  `json:"strategy"`
	ActiveAccounts int     `json:"active_accounts"`
	TotalAccounts  int     `json:"total_accounts"`
	CurrentRPM     int     `json:"current_rpm"`
	WindowLimit    int     `json:"window_limit"`
	MedianTTFBMs   float64 `json:"median_ttfb_ms"`
	HedgeEnabled   bool    `json:"hedge_enabled"`
	Default        bool    `json:"is_default"`
}

// SingboxDashboard — краткий статус sidecar для дашборда.
type SingboxDashboard struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Flavor    string `json:"flavor"`
	Version   string `json:"version"`
}
