// Package netstack управляет изолированными HTTP-транспортами OCPool:
// отдельный http.Transport на каждый ключ/аккаунт, нативные Direct/HTTP/SOCKS5
// прокси, опциональный uTLS (Chrome), pre-warm соединений, IP-чекер и
// сброс пулов соединений после выхода Windows из сна.
package netstack

import (
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	dialTimeout           = 15 * time.Second
	tlsHandshakeTimeout   = 15 * time.Second
	responseHeaderTimeout = 180 * time.Second
	idleConnTimeout       = 90 * time.Second
	maxIdleConnsPerHost   = 8
)

// TransportConfig описывает параметры транспорта для ключа.
type TransportConfig struct {
	// Key — идентификатор кэша (обычно accountID).
	Key string
	// ProxyURL — "" (direct), http(s)://, socks5://, socks5h:// либо
	// http://127.0.0.1:<port> для локального inbound sing-box.
	ProxyURL string
	// UseUTLS — включить имитацию TLS-отпечатка Chrome.
	UseUTLS bool
}

type entry struct {
	transport *http.Transport
	signature string
}

// Manager хранит и переиспользует транспорты по ключам.
type Manager struct {
	mu      sync.Mutex
	entries map[string]*entry
	useUTLS bool
}

// NewManager создаёт менеджер транспортов.
func NewManager(useUTLS bool) *Manager {
	return &Manager{entries: make(map[string]*entry), useUTLS: useUTLS}
}

// SetUTLS переключает глобальный флаг uTLS (применяется к новым/пересобранным транспортам).
func (m *Manager) SetUTLS(v bool) {
	m.mu.Lock()
	m.useUTLS = v
	m.mu.Unlock()
}

// UTLS возвращает текущее значение глобального флага.
func (m *Manager) UTLS() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.useUTLS
}

func signature(cfg TransportConfig, globalUTLS bool) string {
	utls := cfg.UseUTLS || globalUTLS
	return cfg.ProxyURL + "|utls=" + boolStr(utls)
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// Get возвращает кэшированный транспорт для ключа либо создаёт новый.
// При изменении прокси/режима TLS старый транспорт закрывается и собирается заново.
func (m *Manager) Get(cfg TransportConfig) (*http.Transport, error) {
	m.mu.Lock()
	globalUTLS := m.useUTLS
	sig := signature(cfg, globalUTLS)
	if e, ok := m.entries[cfg.Key]; ok && e.signature == sig {
		tp := e.transport
		m.mu.Unlock()
		return tp, nil
	}
	m.mu.Unlock()

	tp, err := buildTransport(cfg, globalUTLS)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	if old, ok := m.entries[cfg.Key]; ok {
		old.transport.CloseIdleConnections()
	}
	m.entries[cfg.Key] = &entry{transport: tp, signature: sig}
	m.mu.Unlock()
	return tp, nil
}

// Client возвращает http.Client без общего таймаута (таймауты заданы на транспорте;
// общий Client.Timeout обязан быть 0 для длинных SSE-стримов, ТЗ п.4.2.17).
func (m *Manager) Client(cfg TransportConfig) (*http.Client, error) {
	tp, err := m.Get(cfg)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: tp, Timeout: 0}, nil
}

// CloseIdle закрывает все idle-соединения (используется после пробуждения Windows).
func (m *Manager) CloseIdle() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		e.transport.CloseIdleConnections()
	}
}

// CloseKey закрывает и удаляет транспорт конкретного ключа.
func (m *Manager) CloseKey(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[key]; ok {
		e.transport.CloseIdleConnections()
		delete(m.entries, key)
	}
}

// CloseAll закрывает все транспорты (завершение работы).
func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		e.transport.CloseIdleConnections()
	}
	m.entries = make(map[string]*entry)
}

// baseDialer возвращает net.Dialer с таймаутами по ТЗ.
func baseDialer() *net.Dialer {
	return &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
}

// newBaseTransport задаёт общие параметры транспорта.
func newBaseTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           baseDialer().DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   maxIdleConnsPerHost,
		IdleConnTimeout:       idleConnTimeout,
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ResponseHeaderTimeout: responseHeaderTimeout,
		ExpectContinueTimeout: 1 * time.Second,
	}
}
