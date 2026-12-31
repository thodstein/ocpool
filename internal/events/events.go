// Package events — внутрипроцессная шина событий OCPool.
// Используется для SSE Live Logs, обновления дашборда и прогресса обновления.
// Публикация никогда не блокирует горячий путь прокси: медленные подписчики
// получают отбрасывание отдельных событий, а не остановку data plane.
package events

import (
	"sync"
	"time"
)

// Event — одно событие шины.
type Event struct {
	Type string `json:"type"`
	Time string `json:"time"`
	Data any    `json:"data,omitempty"`
}

// Известные типы событий.
const (
	TypeRequest      = "request"      // завершён HTTP-запрос к upstream
	TypeSwitch       = "switch"       // переключение ключа / failover
	TypeState        = "state"        // изменение состояния аккаунта
	TypeSingbox      = "singbox"      // событие sidecar
	TypeUpdate       = "update"       // прогресс самообновления
	TypeOpencode     = "opencode"     // событие интеграции с OpenCode
	TypeIP           = "ip"           // результаты IP-проверок
	TypeNotification = "notification" // Toast/уведомление
	TypeLog          = "log"          // произвольная строка живого лога
	TypeDashboard    = "dashboard"    // снапшот метрик дашборда
)

// Subscriber — подписка на шину.
type Subscriber struct {
	id  int
	ch  chan Event
	hub *Hub
}

// C возвращает канал событий подписчика.
func (s *Subscriber) C() <-chan Event { return s.ch }

// Close отписывает подписчика.
func (s *Subscriber) Close() { s.hub.Unsubscribe(s) }

// Hub — потокобезопасная шина событий.
type Hub struct {
	mu     sync.RWMutex
	nextID int
	subs   map[int]*Subscriber
	// Dropped суммарное число событий, отброшенных для медленных подписчиков.
	dropped int64
}

// NewHub создаёт шину.
func NewHub() *Hub {
	return &Hub{subs: make(map[int]*Subscriber)}
}

// Subscribe регистрирует нового подписчика с буфером buf.
func (h *Hub) Subscribe(buf int) *Subscriber {
	if buf <= 0 {
		buf = 256
	}
	h.mu.Lock()
	h.nextID++
	s := &Subscriber{id: h.nextID, ch: make(chan Event, buf), hub: h}
	h.subs[s.id] = s
	h.mu.Unlock()
	return s
}

// Unsubscribe удаляет подписчика и закрывает его канал.
func (h *Hub) Unsubscribe(s *Subscriber) {
	if s == nil {
		return
	}
	h.mu.Lock()
	if _, ok := h.subs[s.id]; ok {
		delete(h.subs, s.id)
		close(s.ch)
	}
	h.mu.Unlock()
}

// Publish публикует событие всем подписчикам без блокировки.
func (h *Hub) Publish(typ string, data any) {
	ev := Event{Type: typ, Time: time.Now().UTC().Format(time.RFC3339), Data: data}
	h.mu.RLock()
	subs := make([]*Subscriber, 0, len(h.subs))
	for _, s := range h.subs {
		subs = append(subs, s)
	}
	h.mu.RUnlock()
	for _, s := range subs {
		select {
		case s.ch <- ev:
		default:
			// Медленный подписчик: отбрасываем событие, не блокируя прокси.
			h.mu.Lock()
			h.dropped++
			h.mu.Unlock()
		}
	}
}

// DroppedCount возвращает число отброшенных из-за медленных подписчиков событий.
func (h *Hub) DroppedCount() int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.dropped
}

// SubscriberCount возвращает текущее число подписчиков.
func (h *Hub) SubscriberCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}
