package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/rotator"
	"ocpool/internal/storage"
)

type endpointKind string

const (
	epChat      endpointKind = "chat"
	epResponses endpointKind = "responses"
	epMessages  endpointKind = "messages"
	epModels    endpointKind = "models"
	epOther     endpointKind = "other"
)

type requestMeta struct {
	pool       *storage.Pool
	suffix     string
	kind       endpointKind
	model      string
	stream     bool
	rawSession string
	method     string
	startedAt  time.Time
}

type liveResponse struct {
	resp      *http.Response
	body      io.ReadCloser
	prefix    []byte
	ttfb      time.Duration
	proxyNode *storage.ProxyNode
	proxyURL  string
	cancel    context.CancelFunc
}

type failResult struct {
	info rotator.FailureInfo
	kind rotator.FailureKind
}

type attemptResult struct {
	sel  *rotator.Selection
	live *liveResponse
	fail *failResult
}

// proxyRequest — точка входа data plane после авторизации и маршрутизации.
func (h *Handler) proxyRequest(w http.ResponseWriter, r *http.Request, poolID, suffix string) {
	ctx := r.Context()
	started := time.Now()

	pool, err := h.resolvePool(ctx, poolID)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": map[string]any{"message": "пул недоступен: " + err.Error(), "type": "pool_unavailable"},
		})
		return
	}

	meta := requestMeta{
		pool:      pool,
		suffix:    suffix,
		method:    r.Method,
		startedAt: started,
	}

	// Чтение тела (для методов с телом).
	var bb *bufferedBody
	if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
		bb, err = h.guard.ReadBody(r.Body, r.ContentLength)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"message": "ошибка чтения тела: " + err.Error()}})
			return
		}
		defer bb.Release(h.guard)
	}

	// Определяем тип эндпоинта и метаданные из тела.
	var bodyBytes []byte
	var bodyReader io.Reader
	contentLength := r.ContentLength
	if bb != nil {
		if bb.passThrough {
			bodyReader = bb.reader
			contentLength = -1
		} else {
			bodyBytes = bb.data
			// include_usage только для /chat/completions со stream:true.
			if strings.Contains(suffix, "/chat/completions") && gjson.GetBytes(bodyBytes, "stream").Bool() {
				if injected, ierr := sjson.SetBytes(bodyBytes, "stream_options.include_usage", true); ierr == nil {
					bodyBytes = injected
				}
			}
			meta.stream = gjson.GetBytes(bodyBytes, "stream").Bool()
			if m, ok := extractModelJSON(bodyBytes); ok {
				meta.model = m
			}
			contentLength = int64(len(bodyBytes))
		}
	}
	meta.kind = classifyEndpoint(suffix)

	// Free-only пул: платные модели и неподдерживаемые эндпоинты отклоняем
	// до выбора ключа, чтобы не тратить квоту аккаунтов.
	if !h.enforceFreeOnly(w, r, meta, bb != nil && !bb.passThrough) {
		return
	}

	// Сессия: заголовок или синтетический стабильный ID из начала диалога.
	rawSession := r.Header.Get("X-Opencode-Session")
	if rawSession == "" {
		rawSession = r.Header.Get("X-Session-Id")
	}
	if rawSession == "" {
		rawSession = crypto.StableSyntheticSession(conversationFingerprint(bodyBytes))
	}
	meta.rawSession = rawSession

	// Пул-маршрутизатор: у пула есть источники (pool_sources) — обслуживаем
	// запросы через них с автоматическим переключением между источниками.
	if sources, serr := h.store.ListSources(ctx, pool.ID); serr == nil && len(sources) > 0 {
		h.handleRouter(w, r, pool, meta, bodyBytes, bb != nil && !bb.passThrough, sources)
		return
	}

	// WebSocket для /responses.
	if meta.kind == epResponses && isWebSocketUpgrade(r) {
		h.serveResponsesWS(w, r, pool, meta, bodyBytes)
		return
	}

	// Кэш /models на 15 минут.
	if meta.kind == epModels && r.Method == http.MethodGet {
		if entry := h.modelsCacheGet(pool.ID); entry != nil {
			h.writeModelsCache(w, entry, pool.FreeOnly)
			return
		}
	}

	// Pass-through (большое тело / переполнение OOM-бюджета): без retry.
	if bb != nil && bb.passThrough {
		sel, serr := h.engine.Select(ctx, rotator.SelectRequest{PoolID: pool.ID, SessionKey: rawSession})
		if serr != nil {
			h.writeNoKey(w, serr)
			return
		}
		res := h.attemptOnce(ctx, sel, meta, r.Header, bodyReader, contentLength)
		if res.live != nil {
			h.commitLive(w, r, meta, res, started, 0, false)
		} else {
			h.engine.ReportFailure(ctx, sel.Account.ID, res.fail.info)
			h.engine.Release(sel.Account.ID)
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": map[string]any{"message": "upstream недоступен (pass-through)"}})
		}
		return
	}

	maxAttempts := h.maxAttempts(ctx, pool.ID)
	excluded := map[string]bool{}
	retries := 0
	hedged := false
	var lastFail *failResult
	var lastSel *rotator.Selection

	for attempt := 0; attempt < maxAttempts; attempt++ {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// «Турбо-дубль»: параллельная копия на втором ключе, если основной
		// не ответил заголовками за hedgeDelay. Только первый раунд.
		if attempt == 0 && h.hedgeEnabled && pool.HedgeEnabled && len(bodyBytes) > 0 && hedgeEligible(meta) {
			winner, hedgeUsed := h.runHedgeRound(ctx, pool, meta, r.Header, bodyBytes, excluded)
			if hedgeUsed && winner != nil {
				hedged = true
				if winner.live != nil {
					h.commitLive(w, r, meta, winner, started, retries, true)
					return
				}
				if winner.fail != nil {
					lastFail = winner.fail
					lastSel = winner.sel
					h.engine.ReportFailure(ctx, winner.sel.Account.ID, winner.fail.info)
					h.engine.Release(winner.sel.Account.ID)
					excluded[winner.sel.Account.ID] = true
					retries++
					continue
				}
			}
		}

		sel, err := h.engine.Select(ctx, rotator.SelectRequest{
			PoolID:     pool.ID,
			SessionKey: rawSession,
			Exclude:    excluded,
		})
		if err != nil {
			if lastFail != nil {
				break
			}
			h.writeNoKey(w, err)
			return
		}

		res := h.attemptOnce(ctx, sel, meta, r.Header, bytes.NewReader(bodyBytes), int64(len(bodyBytes)))
		if res.live != nil {
			h.commitLive(w, r, meta, res, started, retries, hedged)
			return
		}

		// Pre-stream отказ: классифицируем, штрафуем, повторяем на другом ключе.
		lastFail = res.fail
		lastSel = sel
		h.engine.ReportFailure(ctx, sel.Account.ID, res.fail.info)
		h.engine.Release(sel.Account.ID)
		excluded[sel.Account.ID] = true
		retries++
		h.publishSwitch(pool.ID, sel.Account.ID, res.fail.kind)
	}

	// Все попытки исчерпаны.
	status := http.StatusBadGateway
	msg := "все ключи пула недоступны"
	if lastFail != nil {
		if lastFail.info.Status > 0 && lastFail.info.Status < 500 {
			status = lastFail.info.Status
		}
		msg = "upstream error: " + string(lastFail.kind)
	}
	h.recordFinalFailure(ctx, meta, lastSel, lastFail, started, retries, hedged)
	writeJSON(w, status, map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    "upstream_error",
			"retries": retries,
		},
	})
}

func (h *Handler) resolvePool(ctx context.Context, poolID string) (*storage.Pool, error) {
	if poolID != "" {
		if p, err := h.store.GetPool(ctx, poolID); err == nil {
			// Отключённый пул (enabled=false) не обслуживает запросы даже по прямому пути.
			if !p.Enabled {
				return nil, fmt.Errorf("пул %s отключён", p.ID)
			}
			return p, nil
		}
	}
	return h.store.GetDefaultPool(ctx)
}

func (h *Handler) maxAttempts(ctx context.Context, poolID string) int {
	accs, err := h.store.ListAccounts(ctx, poolID)
	n := 0
	if err == nil {
		for _, a := range accs {
			if a.State != storage.StateDisabled {
				n++
			}
		}
	}
	if n <= 0 {
		n = 1
	}
	if n > 10 {
		n = 10
	}
	return n
}

func classifyEndpoint(suffix string) endpointKind {
	s := normalizedSuffix(suffix)
	switch {
	case strings.Contains(s, "/chat/completions"):
		return epChat
	case strings.Contains(s, "/messages"):
		return epMessages
	case strings.Contains(s, "/responses"):
		return epResponses
	case s == "/models":
		return epModels
	default:
		return epOther
	}
}

func conversationFingerprint(body []byte) string {
	if len(body) == 0 {
		return "empty"
	}
	model := gjson.GetBytes(body, "model").String()
	first := gjson.GetBytes(body, "messages.0.content")
	var content string
	if first.Type == gjson.String {
		content = first.String()
	} else if first.IsArray() {
		content = first.Get("0.text").String()
		if content == "" {
			content = first.Raw
		}
	} else {
		content = first.Raw
	}
	if len(content) > 2048 {
		content = content[:2048]
	}
	return model + "|" + content
}

func hedgeEligible(meta requestMeta) bool {
	if meta.kind == epMessages {
		return false // тела /messages не модифицируем; hedge допустим, но консервативно выключим
	}
	m := strings.ToLower(meta.model)
	for _, bad := range []string{"reasoning", "o1", "o3", "o4", "think", "r1"} {
		if strings.Contains(m, bad) {
			return false
		}
	}
	return true
}

func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusPaymentRequired, http.StatusUnauthorized,
		http.StatusForbidden, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout, 529:
		return true
	}
	return false
}

func (h *Handler) publishSwitch(poolID, accountID string, kind rotator.FailureKind) {
	if h.hub == nil {
		return
	}
	h.hub.Publish(events.TypeSwitch, map[string]any{
		"pool": poolID, "account_id": accountID, "reason": string(kind),
		"at": time.Now().UTC().Format(time.RFC3339),
	})
}

var errNoLive = errors.New("no live response")
