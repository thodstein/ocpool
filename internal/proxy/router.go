package proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/tidwall/sjson"

	"ocpool/internal/crypto"
	"ocpool/internal/netstack"
	"ocpool/internal/rotator"
	"ocpool/internal/storage"
)

// handleRouter — обслуживание запроса пула-маршрутизатора (у пула есть
// источники pool_sources). Поддерживает:
//   - GET /models: объединение карт моделей источников;
//   - POST /chat/completions, /responses, /messages: выбор источников по модели
//     (priority ASC, затем created_at, id), автоматическое переключение на
//     следующий источник при отказе/лимите/сети, cooldown пары
//     «источник + модель» (см. router_limit.go) и RPM-пейсинг выученных лимитов.
func (h *Handler) handleRouter(w http.ResponseWriter, r *http.Request, pool *storage.Pool, meta requestMeta, bodyBytes []byte, bodyKnown bool, sources []*storage.Source) {
	ctx := r.Context()
	started := time.Now()
	norm := normalizedSuffix(meta.suffix)

	if meta.kind == epModels {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
				"error": map[string]any{"message": "метод " + r.Method + " для /models не поддерживается", "type": "invalid_request_error"},
			})
			return
		}
		if norm != "/models" {
			writeJSON(w, http.StatusNotFound, map[string]any{
				"error": map[string]any{"message": "точечный запрос модели не поддерживается", "type": "not_found"},
			})
			return
		}
		h.routerModels(w, sources)
		return
	}

	if meta.kind != epChat && meta.kind != epResponses && meta.kind != epMessages {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{
				"message": "пул-маршрутизатор поддерживает GET /models и POST /chat/completions, /responses, /messages",
				"type":    "not_found",
			},
		})
		return
	}
	if isWebSocketUpgrade(r) {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"error": map[string]any{"message": "WebSocket /responses не поддерживается пулом-маршрутизатором", "type": "not_supported"},
		})
		return
	}
	want := "/chat/completions"
	switch meta.kind {
	case epResponses:
		want = "/responses"
	case epMessages:
		want = "/messages"
	}
	if norm != want {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error": map[string]any{"message": "операция " + norm + " не поддерживается пулом-маршрутизатором", "type": "not_found"},
		})
		return
	}
	if !bodyKnown || len(bodyBytes) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"message": "не удалось прочитать тело запроса", "type": "invalid_request_error"},
		})
		return
	}
	model := strings.TrimSpace(meta.model)
	if model == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": map[string]any{"message": "в запросе не указана модель (поле model)", "type": "invalid_request_error"},
		})
		return
	}

	// Кандидаты: включённые источники с данной моделью в карте, не в cooldown/INVALID.
	now := time.Now()
	type candidate struct {
		src           *storage.Source
		upstreamModel string
	}
	var cands []candidate
	var inCooldown int
	var retryAt time.Time
	for _, s := range sources {
		if !s.Enabled || s.State == storage.StateInvalid || s.State == storage.StateDisabled {
			continue
		}
		um, ok := s.ModelMap[model]
		if !ok {
			continue
		}
		if s.CooldownUntil != nil && s.CooldownUntil.After(now) {
			inCooldown++
			if retryAt.IsZero() || s.CooldownUntil.Before(retryAt) {
				retryAt = *s.CooldownUntil
			}
			continue
		}
		if until, cooling := h.cooldownModelUntil(s.ID, model, now); cooling {
			inCooldown++
			if retryAt.IsZero() || until.Before(retryAt) {
				retryAt = until
			}
			continue
		}
		cands = append(cands, candidate{src: s, upstreamModel: um})
	}
	if len(cands) == 0 {
		msg := "модель " + model + " недоступна: нет активных источников"
		if inCooldown > 0 {
			msg += " (источников в cooldown: " + itoa(inCooldown) + ")"
			if d := time.Until(retryAt); d > 0 {
				secs := int((d + time.Second - 1) / time.Second)
				if secs < 1 {
					secs = 1
				}
				w.Header().Set("Retry-After", itoa(secs))
			}
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"message": msg, "type": "no_source"},
		})
		return
	}

	rawSession := meta.rawSession
	sessionHash := crypto.HashSession(rawSession)
	attempts := 0
	lastStatus := 0
	lastReason := ""
	for _, c := range cands {
		// RPM-пейсинг: если для пары «источник + модель» уже выучен лимит
		// (из 429-ответа), ждём свободный слот вместо повторного 429.
		if !h.waitModelSlot(ctx, c.src.ID, model) {
			return
		}
		attempts++
		attemptBody := bodyBytes
		if c.upstreamModel != model {
			if nb, serr := sjson.SetBytes(bodyBytes, "model", c.upstreamModel); serr == nil {
				attemptBody = nb
			}
		}
		res := h.attemptSource(ctx, r, meta, c.src, attemptBody)
		if res.live != nil {
			bctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = h.store.RecordSourceSuccess(bctx, c.src.ID)
			cancel()
			h.clearModelCooldown(c.src.ID, model)
			sel := &rotator.Selection{
				Pool:        pool,
				Account:     &storage.Account{ID: c.src.ID, Label: c.src.Name},
				SessionID:   crypto.DeriveSessionID(rawSession, "src:"+c.src.ID, h.engine.Salt(), now),
				SessionHash: sessionHash,
			}
			h.commitLive(w, r, meta, &attemptResult{sel: sel, live: res.live}, started, attempts-1, false)
			return
		}
		if res.fail == nil {
			continue
		}
		kind := res.fail.kind
		status := res.fail.info.Status
		if status > 0 {
			lastStatus = status
		}
		lastReason = string(kind)
		if status > 0 {
			lastReason += " HTTP " + itoa(status)
		}
		if kind == rotator.KindNone {
			// Клиент отменил запрос — остальные источники не трогаем.
			break
		}
		nowF := time.Now()
		dec := rotator.DecideCooldown(kind, 0, 0, res.fail.info.Headers, nowF)
		if kind == rotator.KindRateLimit {
			// Google отдаёт точное время разблокировки в теле 429 («Please retry in 42.09s»).
			if d, ok := parseRetryHint(res.fail.info.Body); ok {
				dec.Until = nowF.Add(d)
			}
			// Учим RPM-лимит модели, чтобы дальше разводить запросы по окну.
			if limit, ok := parseRPMLimit(res.fail.info.Body); ok {
				h.setModelRPMLimit(c.src.ID, model, limit)
			}
		}
		bctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if kind == rotator.KindInvalidAuth {
			// 401 — проблема ключа всего источника: INVALID до ручного reset.
			_ = h.store.RecordSourceFailure(bctx, c.src.ID, dec.State, nil, lastReason, status)
		} else {
			// Остальные отказы — пауза только для пары «источник + модель»:
			// другие модели источника (со своими лимитами) продолжают работать,
			// поэтому источник в БД остаётся ACTIVE с last_error.
			if !dec.Until.IsZero() {
				h.setModelCooldown(c.src.ID, model, dec.Until)
			}
			_ = h.store.RecordSourceFailure(bctx, c.src.ID, storage.StateActive, nil, lastReason, status)
		}
		cancel()
		h.publishSwitch(pool.ID, c.src.ID, kind)
	}

	status := http.StatusBadGateway
	if lastStatus > 0 && lastStatus < 500 {
		status = lastStatus
	}
	msg := "все источники модели " + model + " недоступны"
	if lastReason != "" {
		msg += ": " + lastReason
	}
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    "upstream_error",
			"retries": attempts,
		},
	})
}

// routerModels отдаёт объединённый список моделей всех активных источников пула.
func (h *Handler) routerModels(w http.ResponseWriter, sources []*storage.Source) {
	seen := map[string]bool{}
	ids := make([]string, 0, 32)
	for _, s := range sources {
		if !s.Enabled || s.State == storage.StateInvalid || s.State == storage.StateDisabled {
			continue
		}
		for clientModel := range s.ModelMap {
			if seen[clientModel] {
				continue
			}
			seen[clientModel] = true
			ids = append(ids, clientModel)
		}
	}
	sort.Strings(ids)
	data := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		data = append(data, map[string]any{
			"id":       id,
			"object":   "model",
			"owned_by": "ocpool-router",
			"name":     id,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// resolveSourceProxy возвращает URL прокси источника (нативный или локальный inbound sing-box).
func (h *Handler) resolveSourceProxy(ctx context.Context, src *storage.Source) (string, *storage.ProxyNode, error) {
	if src.ProxyID == nil || *src.ProxyID == "" {
		return "", nil, nil
	}
	node, err := h.store.GetProxy(ctx, *src.ProxyID)
	if err != nil {
		return "", nil, err
	}
	switch node.Protocol {
	case "direct", "":
		return "", node, nil
	case "http", "https", "socks5", "socks5h":
		return node.URI, node, nil
	default:
		if node.LocalPort != nil && *node.LocalPort > 0 {
			return "http://127.0.0.1:" + itoa(*node.LocalPort), node, nil
		}
		return "", node, &SidecarNotReadyError{Protocol: node.Protocol}
	}
}

// attemptSource выполняет одну попытку запроса к источнику-роутеру.
func (h *Handler) attemptSource(parent context.Context, r *http.Request, meta requestMeta, src *storage.Source, body []byte) *sourceAttempt {
	proxyURL, node, perr := h.resolveSourceProxy(parent, src)
	if perr != nil {
		return &sourceAttempt{fail: &failResult{
			kind: rotator.KindProxy,
			info: rotator.FailureInfo{ProxyError: true, Network: true},
		}}
	}
	tp, terr := h.net.Get(netstack.TransportConfig{Key: "src-" + src.ID, ProxyURL: proxyURL})
	if terr != nil {
		return &sourceAttempt{fail: &failResult{
			kind: rotator.KindProxy,
			info: rotator.FailureInfo{ProxyError: true},
		}}
	}

	upstreamURL := strings.TrimRight(src.BaseURL, "/") + meta.suffix
	attemptCtx, cancel := context.WithCancel(parent)
	req, err := http.NewRequestWithContext(attemptCtx, meta.method, upstreamURL, bytes.NewReader(body))
	if err != nil {
		cancel()
		return &sourceAttempt{fail: &failResult{kind: rotator.KindClient}}
	}
	req.ContentLength = int64(len(body))

	sessionID := crypto.DeriveSessionID(meta.rawSession, "src:"+src.ID, h.engine.Salt(), time.Now())
	hdr := make(http.Header)
	applyUpstreamHeaders(hdr, r.Header, src.APIKey, sessionID, "src:"+src.ID, h.engine.Salt(), meta.pool.ID, true)
	if src.APIKey == "" {
		hdr.Del("Authorization")
		hdr.Del("X-Api-Key")
	}
	if hdr.Get("Content-Type") == "" {
		hdr.Set("Content-Type", "application/json")
	}
	req.Header = hdr

	start := time.Now()
	resp, rerr := tp.RoundTrip(req)
	ttfb := time.Since(start)
	if rerr != nil {
		cancel()
		if parent.Err() != nil {
			return &sourceAttempt{fail: &failResult{kind: rotator.KindNone, info: rotator.FailureInfo{ContextCancel: true}}}
		}
		isProxy := strings.Contains(rerr.Error(), "proxy") || strings.Contains(rerr.Error(), "CONNECT") || proxyURL != ""
		return &sourceAttempt{fail: &failResult{
			kind: mapNetworkKind(isProxy),
			info: rotator.FailureInfo{Network: true, ProxyError: isProxy},
		}}
	}

	if isRetryableStatus(resp.StatusCode) {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		cancel()
		info := rotator.FailureInfo{Status: resp.StatusCode, Headers: resp.Header, Body: snippet}
		kind := rotator.ClassifyFailure(info)
		// 429 «inference service is overloaded» и подобные — transient, не штрафуем источник надолго.
		return &sourceAttempt{fail: &failResult{info: info, kind: kind}}
	}
	if resp.StatusCode == http.StatusBadRequest {
		snippet, rerr2 := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		info := rotator.FailureInfo{Status: resp.StatusCode, Headers: resp.Header, Body: snippet}
		if kind := rotator.ClassifyBadRequest(info); kind != rotator.KindClient {
			_ = resp.Body.Close()
			cancel()
			return &sourceAttempt{fail: &failResult{info: info, kind: kind}}
		}
		var lb io.ReadCloser
		if rerr2 == nil && len(snippet) >= 64<<10 {
			lb = io.NopCloser(io.MultiReader(bytes.NewReader(snippet), resp.Body))
		} else {
			_ = resp.Body.Close()
			lb = io.NopCloser(bytes.NewReader(snippet))
		}
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		return &sourceAttempt{live: &liveResponse{resp: resp, body: lb, ttfb: ttfb, proxyNode: node, proxyURL: proxyURL, cancel: cancel}}
	}

	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode == http.StatusOK && strings.Contains(ct, "text/event-stream") {
		prefix, rest, serr := readFirstSSEEvent(resp.Body)
		if serr != nil && serr != io.EOF {
			_ = resp.Body.Close()
			cancel()
			return &sourceAttempt{fail: &failResult{kind: rotator.KindTransient, info: rotator.FailureInfo{Network: true}}}
		}
		if rotator.IsSSEErrorChunk(prefix) {
			_ = resp.Body.Close()
			cancel()
			info := rotator.FailureInfo{Status: resp.StatusCode, Headers: resp.Header, Body: prefix}
			return &sourceAttempt{fail: &failResult{kind: rotator.ClassifyFailure(info), info: info}}
		}
		return &sourceAttempt{live: &liveResponse{
			resp: resp, body: io.NopCloser(rest), prefix: prefix, ttfb: ttfb,
			proxyNode: node, proxyURL: proxyURL, cancel: cancel,
		}}
	}
	return &sourceAttempt{live: &liveResponse{resp: resp, body: resp.Body, ttfb: ttfb, proxyNode: node, proxyURL: proxyURL, cancel: cancel}}
}

// sourceAttempt — результат попытки обращения к источнику.
type sourceAttempt struct {
	live *liveResponse
	fail *failResult
}
