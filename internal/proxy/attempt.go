package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"ocpool/internal/netstack"
	"ocpool/internal/rotator"
)

// attemptOnce выполняет одну попытку запроса к upstream выбранным ключом.
// Возвращает либо готовый к коммиту live-ответ, либо классифицированный отказ.
func (h *Handler) attemptOnce(parent context.Context, sel *rotator.Selection, meta requestMeta,
	incoming http.Header, body io.Reader, contentLength int64) *attemptResult {

	acc := sel.Account
	upstreamURL := strings.TrimRight(meta.pool.UpstreamBaseURL, "/") + meta.suffix

	proxyURL, node, perr := h.resolve(parent, acc)
	if perr != nil {
		return &attemptResult{sel: sel, fail: &failResult{
			kind: rotator.KindProxy,
			info: rotator.FailureInfo{ProxyError: true, Network: true},
		}}
	}

	tp, terr := h.net.Get(netstack.TransportConfig{Key: acc.ID, ProxyURL: proxyURL})
	if terr != nil {
		return &attemptResult{sel: sel, fail: &failResult{
			kind: rotator.KindProxy,
			info: rotator.FailureInfo{ProxyError: true, Network: true},
		}}
	}

	attemptCtx, cancel := context.WithCancel(parent)
	req, err := http.NewRequestWithContext(attemptCtx, meta.method, upstreamURL, body)
	if err != nil {
		cancel()
		return &attemptResult{sel: sel, fail: &failResult{
			kind: rotator.KindClient,
			info: rotator.FailureInfo{},
		}}
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}

	dual := h.dualAuth
	applyUpstreamHeaders(req.Header, incoming, acc.APIKey, sel.SessionID, acc.ID, h.engine.Salt(), meta.pool.ID, dual)
	req.Host = "" // транспорт сам выставит Host из URL

	start := time.Now()
	resp, err := tp.RoundTrip(req)
	ttfb := time.Since(start)
	if err != nil {
		cancel()
		// Отмена по вине клиента не штрафует ключ.
		if parent.Err() != nil {
			return &attemptResult{sel: sel, fail: &failResult{
				kind: rotator.KindNone,
				info: rotator.FailureInfo{ContextCancel: true},
			}}
		}
		isProxy := strings.Contains(err.Error(), "proxy") || strings.Contains(err.Error(), "CONNECT") || proxyURL != ""
		return &attemptResult{sel: sel, fail: &failResult{
			kind: mapNetworkKind(isProxy),
			info: rotator.FailureInfo{Network: true, ProxyError: isProxy},
		}}
	}

	// Ошибочные статусы до начала стрима.
	if isRetryableStatus(resp.StatusCode) {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		cancel()
		info := rotator.FailureInfo{
			Status:  resp.StatusCode,
			Headers: resp.Header,
			Body:    snippet,
		}
		kind := rotator.ClassifyFailure(info)
		return &attemptResult{sel: sel, fail: &failResult{info: info, kind: kind}}
	}

	// 400 может означать блокировку ключа/организации (например, запрет обучения
	// на данных запроса): уточняем классификацию по телу и при необходимости
	// уводим запрос на другой ключ. Прочие 400 — клиентская ошибка: отдаём как есть.
	if resp.StatusCode == http.StatusBadRequest {
		snippet, rerr := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		info := rotator.FailureInfo{Status: resp.StatusCode, Headers: resp.Header, Body: snippet}
		if kind := rotator.ClassifyBadRequest(info); kind != rotator.KindClient {
			_ = resp.Body.Close()
			cancel()
			return &attemptResult{sel: sel, fail: &failResult{info: info, kind: kind}}
		}
		// Обычный клиентский 400 отдаём целиком: прочитанный префикс + остаток потока.
		var body io.ReadCloser
		if rerr == nil && len(snippet) >= 64<<10 {
			body = io.NopCloser(io.MultiReader(bytes.NewReader(snippet), resp.Body))
		} else {
			_ = resp.Body.Close()
			body = io.NopCloser(bytes.NewReader(snippet))
		}
		// Длина тела изменилась (префикс + поток) — Content-Length upstream не подходит.
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		return &attemptResult{sel: sel, live: &liveResponse{
			resp: resp, body: body, ttfb: ttfb, proxyNode: node, proxyURL: proxyURL, cancel: cancel,
		}}
	}

	// SSE: инспекция первого события до отправки клиенту.
	contentType := resp.Header.Get("Content-Type")
	isSSE := strings.Contains(contentType, "text/event-stream")
	if resp.StatusCode == http.StatusOK && isSSE {
		prefix, rest, rerr := readFirstSSEEvent(resp.Body)
		if rerr != nil && rerr != io.EOF {
			_ = resp.Body.Close()
			cancel()
			return &attemptResult{sel: sel, fail: &failResult{
				kind: rotator.KindTransient,
				info: rotator.FailureInfo{Network: true},
			}}
		}
		if rotator.IsSSEErrorChunk(prefix) {
			_ = resp.Body.Close()
			cancel()
			info := rotator.FailureInfo{
				Status:  resp.StatusCode,
				Headers: resp.Header,
				Body:    prefix,
			}
			kind := rotator.ClassifyFailure(info)
			return &attemptResult{sel: sel, fail: &failResult{info: info, kind: kind}}
		}
		return &attemptResult{sel: sel, live: &liveResponse{
			resp: resp, body: io.NopCloser(rest), prefix: prefix, ttfb: ttfb,
			proxyNode: node, proxyURL: proxyURL, cancel: cancel,
		}}
	}

	// Обычный ответ (включая не-retryable 4xx) — коммитим клиенту как есть.
	return &attemptResult{sel: sel, live: &liveResponse{
		resp: resp, body: resp.Body, ttfb: ttfb,
		proxyNode: node, proxyURL: proxyURL, cancel: cancel,
	}}
}

func mapNetworkKind(isProxy bool) rotator.FailureKind {
	if isProxy {
		return rotator.KindProxy
	}
	return rotator.KindTransient
}
