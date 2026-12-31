package rotator

import "sync/atomic"

// Metrics — потокобезопасные runtime-счётчики движка.
// Часть метрик (запросы, токены, TTFB) персистится в БД через Recorder;
// эти счётчики отражают события уровня ротации, которые не являются строками лога.
type Metrics struct {
	// Saved429 — число запросов, упреждающе уведённых с ключа из-за RPM-окна
	// (то есть потенциальных 429, которых удалось избежать).
	Saved429 atomic.Int64
	// FailoverRescues — число запросов, успешно повторённых на другом ключе
	// после ошибки до начала стрима.
	FailoverRescues atomic.Int64
	// HedgeWins — число запросов, выигранных «Турбо-дублём».
	HedgeWins atomic.Int64
	// ProactivePauses — число упреждающих пауз SOFT_RPM_PAUSED.
	ProactivePauses atomic.Int64
	// CooldownTransitions — число переходов ключей в cooldown.
	CooldownTransitions atomic.Int64
}

// Snapshot — неизменяемый снимок метрик.
type MetricsSnapshot struct {
	Saved429            int64 `json:"saved_429"`
	FailoverRescues     int64 `json:"failover_rescues"`
	HedgeWins           int64 `json:"hedge_wins"`
	ProactivePauses     int64 `json:"proactive_pauses"`
	CooldownTransitions int64 `json:"cooldown_transitions"`
}

// Snapshot возвращает снимок счётчиков.
func (m *Metrics) Snapshot() MetricsSnapshot {
	return MetricsSnapshot{
		Saved429:            m.Saved429.Load(),
		FailoverRescues:     m.FailoverRescues.Load(),
		HedgeWins:           m.HedgeWins.Load(),
		ProactivePauses:     m.ProactivePauses.Load(),
		CooldownTransitions: m.CooldownTransitions.Load(),
	}
}
