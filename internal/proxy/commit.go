package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/rotator"
	"ocpool/internal/storage"
)

// commitLive отправляет успешный (или терминальный ошибочный) ответ клиенту,
// доносит поток, учитывает токены/метрики и пишет лог.
func (h *Handler) commitLive(w http.ResponseWriter, r *http.Request, meta requestMeta,
	res *attemptResult, started time.Time, retries int, hedged bool) {

	live := res.live
	sel := res.sel
	defer func() {
		if live.cancel != nil {
			live.cancel()
		}
		_ = live.resp.Body.Close()
		h.engine.Release(sel.Account.ID)
	}()

	// Копируем заголовки ответа.
	dst := w.Header()
	for k, vals := range live.resp.Header {
		if hopByHopResponse(k) {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
	isSSE := strings.Contains(live.resp.Header.Get("Content-Type"), "text/event-stream")
	if isSSE {
		dst.Del("Content-Length")
		dst.Set("X-Accel-Buffering", "no")
	}

	// Специальный случай: кэш /models.
	if meta.kind == epModels && live.resp.StatusCode == http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(live.body, 16<<20))
		// В кэше храним сырой ответ upstream, а фильтрацию free-only применяем при
		// отдаче (и на HIT) — смена pool.FreeOnly сразу отражается на выдаче.
		h.modelsCachePut(meta.pool.ID, live.resp.StatusCode, live.resp.Header.Get("Content-Type"), body)
		out := body
		if meta.pool.FreeOnly {
			out = filterFreeModelsJSON(body)
		}
		dst.Set("Content-Type", live.resp.Header.Get("Content-Type"))
		// Тело могло измениться (фильтрация) — длина/валидаторы upstream больше не верны.
		dst.Del("Content-Length")
		dst.Del("ETag")
		dst.Del("Content-MD5")
		dst.Set("Content-Length", strconv.Itoa(len(out)))
		w.WriteHeader(live.resp.StatusCode)
		_, _ = w.Write(out)
		h.recordRequest(meta, sel, live, live.resp.StatusCode, retries, hedged, started, out, nil, false, false)
		h.engine.ReportSuccess(r.Context(), sel.Account.ID, int(live.ttfb.Milliseconds()), 0, 0)
		return
	}

	w.WriteHeader(live.resp.StatusCode)

	var sr streamResult
	if len(live.prefix) > 0 {
		_, _ = w.Write(live.prefix)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	sr = copyStream(w, live.body, h.idle, live.cancel, r.Context(), nil)

	ttfbMS := int(live.ttfb.Milliseconds())

	if sr.idleTimedOut {
		// Поток завис — штрафуем ключ transient (заголовки уже отправлены).
		h.engine.ReportFailure(context.Background(), sel.Account.ID, rotator.FailureInfo{IdleTimeout: true})
	} else if !sr.clientCanceled && live.resp.StatusCode < 500 {
		h.engine.ReportSuccess(r.Context(), sel.Account.ID, ttfbMS, sr.promptTokens, sr.completionTokens)
		// Failover-спасение: запрос успешно обслужен после неудачных попыток на других ключах.
		if retries > 0 {
			h.engine.Metrics().FailoverRescues.Add(1)
		}
	}

	h.recordRequest(meta, sel, live, live.resp.StatusCode, retries, hedged, started, nil, &sr, sr.idleTimedOut, sr.clientCanceled)
}

func hopByHopResponse(k string) bool {
	switch http.CanonicalHeaderKey(k) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade":
		return true
	}
	return false
}

// recordRequest формирует и асинхронно пишет запись журнала + SSE-событие.
func (h *Handler) recordRequest(meta requestMeta, sel *rotator.Selection, live *liveResponse,
	status int, retries int, hedged bool, started time.Time, fullBody []byte, sr *streamResult,
	idle, clientCanceled bool) {

	ttfb := int(live.ttfb.Milliseconds())
	total := int(time.Since(started).Milliseconds())
	logEntry := &storage.RequestLog{
		Timestamp:    time.Now().UTC(),
		PoolID:       meta.pool.ID,
		SessionHash:  strPtr(crypto.HashSession(meta.rawSession)),
		AccountID:    strPtr(sel.Account.ID),
		AccountLabel: strPtr(sel.Account.Label),
		Model:        strPtr(meta.model),
		Endpoint:     strPtr(meta.suffix),
		HTTPStatus:   status,
		Retries:      retries,
		Hedged:       hedged,
		TTFBMs:       &ttfb,
		TotalMs:      &total,
	}
	if live.proxyNode != nil {
		logEntry.ProxyID = strPtr(live.proxyNode.ID)
		if live.proxyNode.ExternalIP != nil {
			logEntry.ExternalIP = live.proxyNode.ExternalIP
		}
	}
	if sr != nil {
		logEntry.PromptTokens = sr.promptTokens
		logEntry.CompletionTokens = sr.completionTokens
	}
	if idle {
		logEntry.ErrorReason = strPtr("stream idle timeout")
	} else if clientCanceled {
		logEntry.ErrorReason = strPtr("client canceled")
	} else if status >= 400 {
		logEntry.ErrorReason = strPtr("upstream status " + itoa(status))
	}

	h.store.Recorder().RecordLog(logEntry)
	if h.hub != nil {
		h.hub.Publish(events.TypeRequest, map[string]any{
			"pool_id":       meta.pool.ID,
			"account_id":    sel.Account.ID,
			"account_label": sel.Account.Label,
			"model":         meta.model,
			"status":        status,
			"ttfb_ms":       ttfb,
			"total_ms":      total,
			"retries":       retries,
			"hedged":        hedged,
			"at":            time.Now().UTC().Format(time.RFC3339),
		})
	}
}

func (h *Handler) recordFinalFailure(ctx context.Context, meta requestMeta, sel *rotator.Selection,
	fail *failResult, started time.Time, retries int, hedged bool) {
	if sel == nil {
		return
	}
	status := 502
	reason := "all keys exhausted"
	if fail != nil {
		if fail.info.Status > 0 {
			status = fail.info.Status
		}
		reason = string(fail.kind)
	}
	ttfb := 0
	total := int(time.Since(started).Milliseconds())
	entry := &storage.RequestLog{
		Timestamp:    time.Now().UTC(),
		PoolID:       meta.pool.ID,
		SessionHash:  strPtr(crypto.HashSession(meta.rawSession)),
		AccountID:    strPtr(sel.Account.ID),
		AccountLabel: strPtr(sel.Account.Label),
		Model:        strPtr(meta.model),
		Endpoint:     strPtr(meta.suffix),
		HTTPStatus:   status,
		Retries:      retries,
		Hedged:       hedged,
		TTFBMs:       &ttfb,
		TotalMs:      &total,
		ErrorReason:  strPtr(reason),
	}
	h.store.Recorder().RecordLog(entry)
}

func (h *Handler) writeNoKey(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error": map[string]any{
			"message": "нет доступных ключей: " + err.Error(),
			"type":    "no_healthy_key",
		},
	})
}

// ---- Кэш /models ----

func (h *Handler) modelsCacheGet(poolID string) *modelsCacheEntry {
	h.modelsMu.Lock()
	defer h.modelsMu.Unlock()
	e := h.modelsCache[poolID]
	if e == nil || time.Since(e.at) > modelsCacheTTL {
		return nil
	}
	return e
}

func (h *Handler) modelsCachePut(poolID string, status int, ct string, body []byte) {
	h.modelsMu.Lock()
	defer h.modelsMu.Unlock()
	h.modelsCache[poolID] = &modelsCacheEntry{status: status, contentType: ct, body: bytes.Clone(body), at: time.Now()}
}

func (h *Handler) writeModelsCache(w http.ResponseWriter, e *modelsCacheEntry, freeOnly bool) {
	ct := e.contentType
	if ct == "" {
		ct = "application/json"
	}
	body := e.body
	if freeOnly {
		body = filterFreeModelsJSON(body)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-OCPool-Cache", "HIT")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(e.status)
	_, _ = w.Write(body)
}

func strPtr(s string) *string { return &s }
