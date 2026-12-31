package proxy

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"ocpool/internal/rotator"
)

// isWebSocketUpgrade проверяет валидный WebSocket handshake.
func isWebSocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

// serveResponsesWS проксирует WebSocket Responses API. Апгрейд клиента
// выполняется только после успешного коннекта к upstream — это позволяет
// прозрачно перебрать ключи при ошибке до установки туннеля.
func (h *Handler) serveResponsesWS(w http.ResponseWriter, r *http.Request, _ any,
	meta requestMeta, _ []byte) {

	ctx := r.Context()
	poolID := meta.pool.ID
	maxAttempts := h.maxAttempts(ctx, poolID)
	excluded := map[string]bool{}

	var upstream *websocket.Conn
	var sel *rotator.Selection
	var dialHeaders http.Header

	for attempt := 0; attempt < maxAttempts; attempt++ {
		s, err := h.engine.Select(ctx, rotator.SelectRequest{
			PoolID: poolID, SessionKey: meta.rawSession, Exclude: excluded,
		})
		if err != nil {
			break
		}
		headers := http.Header{}
		applyUpstreamHeaders(headers, r.Header, s.Account.APIKey, s.SessionID, s.Account.ID,
			h.engine.Salt(), meta.pool.ID, h.dualAuth)

		wsURL := websocketURL(meta.pool.UpstreamBaseURL, meta.suffix)
		dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
			HTTPHeader: headers,
		})
		cancel()
		if err != nil {
			h.engine.ReportFailure(ctx, s.Account.ID, rotator.FailureInfo{Network: true})
			h.engine.Release(s.Account.ID)
			excluded[s.Account.ID] = true
			continue
		}
		upstream = conn
		sel = s
		dialHeaders = headers
		break
	}

	if upstream == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": map[string]any{"message": "не удалось установить WebSocket-соединение ни с одним ключом"},
		})
		return
	}
	defer upstream.Close(websocket.StatusNormalClosure, "pool closed")
	defer h.engine.Release(sel.Account.ID)

	// Принимаем клиентское соединение только после успешного upstream.
	client, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // мы уже проверили Origin на уровне CSRF/loopback; WS с loopback.
	})
	if err != nil {
		return
	}
	defer client.Close(websocket.StatusNormalClosure, "done")

	_ = dialHeaders

	// Два направления копируются независимо; завершение любого закрывает оба.
	done := make(chan struct{}, 2)
	go h.pumpWS(ctx, client, upstream, done)
	go h.pumpWS(ctx, upstream, client, done)
	<-done
}

// pumpWS копирует сообщения между двумя WS-соединениями.
func (h *Handler) pumpWS(ctx context.Context, dst, src *websocket.Conn, done chan<- struct{}) {
	defer func() { done <- struct{}{} }()
	for {
		typ, data, err := src.Read(ctx)
		if err != nil {
			return
		}
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err = dst.Write(wctx, typ, data)
		cancel()
		if err != nil {
			return
		}
	}
}

// websocketURL строит ws(s):// URL из HTTP base и suffix.
func websocketURL(base, suffix string) string {
	u := strings.TrimRight(base, "/") + suffix
	u = strings.Replace(u, "https://", "wss://", 1)
	u = strings.Replace(u, "http://", "ws://", 1)
	return u
}
