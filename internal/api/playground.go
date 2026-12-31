package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"ocpool/internal/storage"
)

// ---------------- AI Studio (встроенный чат с моделями пула) ----------------

// playgroundModels — GET /api/v1/playground/models: список моделей пула по умолчанию.
func (s *Server) playgroundModels(w http.ResponseWriter, r *http.Request) {
	pool, err := s.deps.Store.GetDefaultPool(r.Context())
	if err != nil {
		writeError(w, 503, "нет доступного пула по умолчанию")
		return
	}
	models, err := s.fetchPoolModels(r.Context(), pool)
	if err != nil {
		writeError(w, 502, "не удалось получить список моделей: "+err.Error())
		return
	}
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	writeJSON(w, 200, map[string]any{"pool_id": pool.ID, "pool_name": pool.Name, "models": ids})
}

type playgroundChatReq struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Messages  []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

// playgroundChat — POST /api/v1/playground/chat: чат через пул по умолчанию
// (тот же data plane, что и у OpenCode: ротация ключей/источников и переключение).
func (s *Server) playgroundChat(w http.ResponseWriter, r *http.Request) {
	var req playgroundChatReq
	if err := decodeLenient(r, &req); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		writeError(w, 400, "model обязателен")
		return
	}
	if len(req.Messages) == 0 {
		writeError(w, 400, "messages обязательны")
		return
	}
	pool, err := s.deps.Store.GetDefaultPool(r.Context())
	if err != nil {
		writeError(w, 503, "нет доступного пула по умолчанию")
		return
	}
	token, _ := s.deps.Store.GetSetting(r.Context(), storage.SettingLocalProxyToken, "")
	maxTok := req.MaxTokens
	if maxTok <= 0 || maxTok > 8192 {
		maxTok = 2048
	}
	payload := map[string]any{
		"model":      req.Model,
		"messages":   req.Messages,
		"max_tokens": maxTok,
		"stream":     false,
	}
	body, _ := json.Marshal(payload)
	url := s.publicBaseURL(r) + "/pool/" + pool.ID + "/v1/chat/completions"
	creq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	creq.Header.Set("Content-Type", "application/json")
	creq.Header.Set("Authorization", "Bearer "+token)
	start := time.Now()
	resp, err := (&http.Client{Timeout: 180 * time.Second}).Do(creq)
	if err != nil {
		writeError(w, 502, "запрос к пулу: "+err.Error())
		return
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	elapsed := time.Since(start).Milliseconds()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := ""
		if json.Unmarshal(data, &e) == nil {
			msg = e.Error.Message
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		writeJSON(w, resp.StatusCode, map[string]any{"error": map[string]any{"message": msg}})
		return
	}
	var out struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
		Usage map[string]any `json:"usage"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		writeError(w, 502, "некорректный ответ пула: "+err.Error())
		return
	}
	content, reasoning, finish := "", "", ""
	if len(out.Choices) > 0 {
		content = out.Choices[0].Message.Content
		reasoning = out.Choices[0].Message.ReasoningContent
		finish = out.Choices[0].FinishReason
	}
	writeJSON(w, 200, map[string]any{
		"model":      req.Model,
		"raw_model":  out.Model,
		"content":    content,
		"reasoning":  reasoning,
		"finish":     finish,
		"usage":      out.Usage,
		"elapsed_ms": elapsed,
		"pool_id":    pool.ID,
	})
}
