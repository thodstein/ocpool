package proxy

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"ocpool/internal/config"
	"ocpool/internal/storage"
)

// extractModelJSON извлекает строковое поле "model" через encoding/json:
// при дублирующихся ключах побеждает ПОСЛЕДНЕЕ значение — так же, как его
// видят upstream-парсеры (JSON.parse, encoding/json, Python json, serde).
// gjson взял бы первое вхождение, что позволяло бы обойти free-only guard.
func extractModelJSON(body []byte) (string, bool) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return "", false
	}
	raw, ok := obj["model"]
	if !ok {
		return "", false
	}
	var model string
	if err := json.Unmarshal(raw, &model); err != nil {
		return "", false
	}
	return model, true
}

// normalizedSuffix приводит суффикс пути к нижнему регистру без хвостовых слэшей.
func normalizedSuffix(suffix string) string {
	s := strings.ToLower(strings.TrimSpace(suffix))
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "/"
	}
	return s
}

// enforceFreeOnly — защита пула «только бесплатные модели» (free_only).
// Вызывается до выбора ключа: платная модель или нераспознанный запрос
// отклоняются локально (HTTP 400) и не расходуют квоту аккаунтов.
// Возвращает true, если запрос можно проксировать дальше.
func (h *Handler) enforceFreeOnly(w http.ResponseWriter, r *http.Request, meta requestMeta, bodyKnown bool) bool {
	pool := meta.pool
	if pool == nil || !pool.FreeOnly {
		return true
	}
	norm := normalizedSuffix(meta.suffix)
	isRead := meta.method == http.MethodGet || meta.method == http.MethodHead

	switch meta.kind {
	case epModels:
		if !isRead {
			h.rejectFreeOnly(w, meta, "метод "+meta.method+" для /models не поддерживается")
			return false
		}
		if norm != "/models" {
			h.rejectFreeOnly(w, meta, "точечный запрос модели "+norm+" не поддерживается")
			return false
		}
		return true
	case epChat, epResponses, epMessages:
		if meta.kind == epResponses && isWebSocketUpgrade(r) {
			h.rejectFreeOnly(w, meta, "WebSocket /responses не поддерживается — используйте HTTP POST /responses или /chat/completions")
			return false
		}
		// Операции над конкретным ответом (/responses/{id}, /responses/{id}/cancel)
		// и иные подпути не содержат model в теле — в free-only пуле запрещены.
		want := "/chat/completions"
		switch meta.kind {
		case epResponses:
			want = "/responses"
		case epMessages:
			want = "/messages"
		}
		if norm != want {
			h.rejectFreeOnly(w, meta, "операция "+norm+" не поддерживается")
			return false
		}
		if !bodyKnown {
			h.rejectFreeOnly(w, meta, "не удалось определить модель запроса (тело отсутствует или слишком большое)")
			return false
		}
		model := strings.TrimSpace(meta.model)
		if model == "" {
			h.rejectFreeOnly(w, meta, "в запросе не указана модель (поле model отсутствует или не строка)")
			return false
		}
		if !config.IsFreeModelID(model) {
			h.rejectFreeOnly(w, meta, "модель "+model+" не является бесплатной")
			return false
		}
		return true
	default:
		// Прочие запросы: GET/HEAD разрешены (кроме точечного доступа к моделям),
		// остальные методы (embeddings, completions и т.п.) не пропускаем —
		// модель в них не проверяется, а платные вызовы тратят квоту.
		if isRead {
			if strings.HasPrefix(norm, "/models/") {
				h.rejectFreeOnly(w, meta, "точечный запрос модели "+norm+" не поддерживается")
				return false
			}
			return true
		}
		h.rejectFreeOnly(w, meta, "эндпоинт "+meta.suffix+" не поддерживается пулом только для бесплатных моделей")
		return false
	}
}

// rejectFreeOnly записывает отказ в журнал и отвечает 400 в формате API клиента
// (Anthropic для /messages, OpenAI-совместимый для остальных).
func (h *Handler) rejectFreeOnly(w http.ResponseWriter, meta requestMeta, reason string) {
	msg := "пул «" + meta.pool.Name + "» принимает только бесплатные модели (" + config.FreeModelSuffix + "): " + reason
	entry := &storage.RequestLog{
		Timestamp:   time.Now().UTC(),
		PoolID:      meta.pool.ID,
		Model:       strPtr(meta.model),
		Endpoint:    strPtr(meta.suffix),
		HTTPStatus:  http.StatusBadRequest,
		ErrorReason: strPtr("free_only"),
	}
	if h.store != nil {
		h.store.Recorder().RecordLog(entry)
	}
	if meta.kind == epMessages {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "invalid_request_error", "message": msg},
		})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"error": map[string]any{"type": "invalid_request_error", "message": msg},
	})
}

// filterFreeModelsJSON оставляет в ответе /models только бесплатные модели.
// Fail-closed: если тело не является ожидаемым списком моделей, возвращается
// пустой список — платные модели из free-only пула не утекают никогда.
func filterFreeModelsJSON(body []byte) []byte {
	empty := []byte(`{"object":"list","data":[]}`)
	if !gjson.ValidBytes(body) {
		return empty
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		return empty
	}
	rawData, ok := doc["data"]
	if !ok {
		return empty
	}
	var items []json.RawMessage
	if err := json.Unmarshal(rawData, &items); err != nil {
		return empty
	}
	free := make([]json.RawMessage, 0, len(items))
	for _, it := range items {
		if config.IsFreeModelID(gjson.GetBytes(it, "id").String()) {
			free = append(free, it)
		}
	}
	filtered, err := json.Marshal(free)
	if err != nil {
		return empty
	}
	doc["data"] = filtered
	out, err := json.Marshal(doc)
	if err != nil {
		return empty
	}
	return out
}
