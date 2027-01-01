package aistudio

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"ocpool/internal/crypto"
	"ocpool/internal/storage"
)

// ErrNotConfigured — cookies AI Studio ещё не сохранены.
var ErrNotConfigured = errors.New("Google AI Studio не подключён: вставьте cookies веб-сессии на странице «AI Studio (Google)»")

// SourceName — имя источника в пуле-маршрутизаторе.
const SourceName = "AI Studio"

// sourcePriority — приоритет источника (уникальные модели, порядок не критичен).
const sourcePriority = 15

// ServiceConfig — зависимости сервиса AI Studio.
type ServiceConfig struct {
	Store      *storage.Store
	Cipher     *crypto.Cipher
	Log        *slog.Logger
	DataDir    string
	PortFn     func() int
	TokenFn    func() string
	ChromePath string
}

// Service — фасад AI Studio для Admin API, data plane и main.
type Service struct {
	store   *storage.Store
	cipher  *crypto.Cipher
	log     *slog.Logger
	dataDir string
	portFn  func() int
	tokenFn func() string
	bridge  *Bridge
	client  *http.Client
}

// NewService создаёт сервис AI Studio (Chrome запускается лениво).
func NewService(cfg ServiceConfig) *Service {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	s := &Service{
		store:   cfg.Store,
		cipher:  cfg.Cipher,
		log:     cfg.Log,
		dataDir: cfg.DataDir,
		portFn:  cfg.PortFn,
		tokenFn: cfg.TokenFn,
		client:  &http.Client{Timeout: 30 * time.Second},
	}
	s.bridge = NewBridge(BridgeConfig{
		ChromePath:     cfg.ChromePath,
		UserDataDir:    filepath.Join(cfg.DataDir, "aistudio-chrome"),
		Log:            cfg.Log,
		OnFreshCookies: s.saveFreshCookies,
	})
	return s
}

// saveFreshCookies сохраняет cookies, которые браузер моста сам обновил
// (Google ротирует __Secure-1PSIDTS и др.) — чтобы хранилище OCPool не старело.
func (s *Service) saveFreshCookies(cookie string) {
	if cookie == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if cur := s.Cookie(ctx); cur == cookie {
		return
	}
	if err := s.saveCookie(ctx, cookie); err != nil {
		s.log.Warn("aistudio: не удалось сохранить обновлённые cookies", "err", err)
	}
}

// BridgeStatus — состояние браузерного моста.
type BridgeStatus struct {
	Running  bool   `json:"running"`
	LoggedIn bool   `json:"logged_in"`
	Error    string `json:"error,omitempty"`
}

// Status — состояние подключения AI Studio.
type Status struct {
	Configured   bool         `json:"configured"`
	CookieNames  []string     `json:"cookie_names"`
	Models       []SavedModel `json:"models"`
	Bridge       BridgeStatus `json:"bridge"`
	ChromeFound  bool         `json:"chrome_found"`
	SourceID     string       `json:"source_id,omitempty"`
	SourceState  string       `json:"source_state,omitempty"`
	SourceError  string       `json:"source_error,omitempty"`
	SourceModels int          `json:"source_models"`
}

// Stop останавливает браузерный мост (при выключении OCPool).
func (s *Service) Stop() { s.bridge.Stop() }

// Cookie возвращает расшифрованную строку cookie ("" если не сохранено).
func (s *Service) Cookie(ctx context.Context) string {
	raw, err := s.store.GetSetting(ctx, storage.SettingAIStudioCookies, "")
	if err != nil || !strings.HasPrefix(raw, "enc:") {
		return ""
	}
	blob, herr := hex.DecodeString(strings.TrimPrefix(raw, "enc:"))
	if herr != nil {
		return ""
	}
	plain, derr := s.cipher.DecryptString(blob)
	if derr != nil {
		return ""
	}
	return plain
}

func (s *Service) saveCookie(ctx context.Context, cookie string) error {
	blob, err := s.cipher.EncryptString(cookie)
	if err != nil {
		return err
	}
	return s.store.SetSetting(ctx, storage.SettingAIStudioCookies, "enc:"+hex.EncodeToString(blob))
}

func (s *Service) savedModels(ctx context.Context) []SavedModel {
	var out []SavedModel
	_ = s.store.GetJSONSetting(ctx, storage.SettingAIStudioModels, &out)
	if out == nil {
		out = []SavedModel{}
	}
	return out
}

func (s *Service) setModels(ctx context.Context, models []SavedModel) error {
	return s.store.SetJSONSetting(ctx, storage.SettingAIStudioModels, models)
}

// Status собирает текущее состояние AI Studio для UI/API.
func (s *Service) Status(ctx context.Context) Status {
	cookie := s.Cookie(ctx)
	st := Status{
		Configured:  cookie != "",
		CookieNames: []string{},
		Models:      s.savedModels(ctx),
		Bridge: BridgeStatus{
			Running:  s.bridge.Running(),
			LoggedIn: s.bridge.LoggedIn(),
			Error:    s.bridge.LastError(),
		},
		ChromeFound: s.bridge.chromePath != "" || FindChrome() != "",
	}
	if cookie != "" {
		st.CookieNames = CookieNames(cookie)
	}
	pool, err := s.store.GetDefaultPool(ctx)
	if err != nil {
		return st
	}
	if srcs, serr := s.store.ListSources(ctx, pool.ID); serr == nil {
		for _, src := range srcs {
			if src.Name != SourceName {
				continue
			}
			st.SourceID = src.ID
			st.SourceState = src.State
			st.SourceModels = len(src.ModelMap)
			if src.LastError != nil {
				st.SourceError = *src.LastError
			}
			break
		}
	}
	return st
}

// Connect проверяет cookies через ListModels, сохраняет их, обновляет модели
// и источник роутера, затем поднимает браузерный мост (best-effort).
func (s *Service) Connect(ctx context.Context, rawInput string) (Status, error) {
	cookie, err := ParseCookieInput(rawInput)
	if err != nil {
		return Status{}, err
	}
	if err := ValidateAIStudioCookie(cookie); err != nil {
		return Status{}, err
	}
	wc := &WebClient{Cookie: cookie, HTTP: s.client}
	all, err := wc.ListModels(ctx)
	if err != nil {
		if errors.Is(err, ErrSessionInvalid) {
			return Status{}, fmt.Errorf("Google не принял сессию AI Studio (%v). Войдите в aistudio.google.com в Chrome, откройте DevTools → Network, обновите страницу и скопируйте свежий запрос ListModels как cURL", err)
		}
		return Status{}, err
	}
	chats := FilterChatModels(all)
	if len(chats) == 0 {
		return Status{}, errors.New("в AI Studio не найдено текстовых чат-моделей")
	}
	if err := s.saveCookie(ctx, cookie); err != nil {
		return Status{}, err
	}
	saved := ToSavedModels(chats)
	if err := s.setModels(ctx, saved); err != nil {
		return Status{}, err
	}
	if _, err := s.ensureSource(ctx, saved); err != nil {
		return Status{}, fmt.Errorf("не удалось обновить источник роутера: %w", err)
	}
	// Прогреваем браузерный мост: проверка входа и подготовка Playground.
	wctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	werr := s.bridge.EnsureRunning(wctx, cookie)
	cancel()
	if werr != nil {
		s.log.Warn("ai studio bridge warm", "err", werr)
	}
	return s.Status(ctx), nil
}

// RefreshModels перечитывает список моделей AI Studio и обновляет источник.
func (s *Service) RefreshModels(ctx context.Context) (Status, error) {
	cookie := s.Cookie(ctx)
	if cookie == "" {
		return s.Status(ctx), ErrNotConfigured
	}
	wc := &WebClient{Cookie: cookie, HTTP: s.client}
	all, err := wc.ListModels(ctx)
	if err != nil {
		return s.Status(ctx), err
	}
	chats := FilterChatModels(all)
	if len(chats) == 0 {
		return s.Status(ctx), errors.New("в AI Studio не найдено текстовых чат-моделей")
	}
	saved := ToSavedModels(chats)
	if err := s.setModels(ctx, saved); err != nil {
		return s.Status(ctx), err
	}
	if _, err := s.ensureSource(ctx, saved); err != nil {
		return s.Status(ctx), fmt.Errorf("не удалось обновить источник роутера: %w", err)
	}
	return s.Status(ctx), nil
}

// Disconnect удаляет cookies, останавливает мост и выключает источник.
func (s *Service) Disconnect(ctx context.Context) (Status, error) {
	s.bridge.Stop()
	if err := s.store.SetSetting(ctx, storage.SettingAIStudioCookies, ""); err != nil {
		return s.Status(ctx), err
	}
	_ = s.store.SetSetting(ctx, storage.SettingAIStudioModels, "")
	if pool, err := s.store.GetDefaultPool(ctx); err == nil {
		if srcs, serr := s.store.ListSources(ctx, pool.ID); serr == nil {
			disabled := false
			for _, src := range srcs {
				if src.Name == SourceName {
					_, _ = s.store.UpdateSource(ctx, src.ID, storage.UpdateSourceInput{Enabled: &disabled})
					_ = s.store.DeleteSource(ctx, src.ID)
				}
			}
		}
	}
	return s.Status(ctx), nil
}

// ensureSource создаёт/обновляет источник «AI Studio» в пуле по умолчанию.
func (s *Service) ensureSource(ctx context.Context, models []SavedModel) (*storage.Source, error) {
	pool, err := s.store.GetDefaultPool(ctx)
	if err != nil {
		return nil, errors.New("пул по умолчанию не найден")
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d/ai-studio/v1", s.portFn())
	apiKey := s.tokenFn()
	mm := ModelMap(models)
	prio := sourcePriority
	enabled := true
	srcs, err := s.store.ListSources(ctx, pool.ID)
	if err != nil {
		return nil, err
	}
	var existing *storage.Source
	for _, src := range srcs {
		if src.Name == SourceName {
			existing = src
			break
		}
	}
	if existing != nil {
		updated, uerr := s.store.UpdateSource(ctx, existing.ID, storage.UpdateSourceInput{
			BaseURL: &baseURL, APIKey: &apiKey, ModelMap: &mm, Priority: &prio, Enabled: &enabled,
		})
		if uerr != nil {
			return nil, uerr
		}
		_ = s.store.ResetSource(ctx, existing.ID)
		return updated, nil
	}
	return s.store.CreateSource(ctx, pool.ID, storage.SourceInput{
		Name: SourceName, BaseURL: baseURL, APIKey: apiKey, ModelMap: mm, Priority: &prio, Enabled: &enabled,
	})
}

// Warm поднимает браузерный мост, если cookies сохранены.
func (s *Service) Warm(ctx context.Context) error {
	cookie := s.Cookie(ctx)
	if cookie == "" {
		return nil
	}
	return s.bridge.EnsureRunning(ctx, cookie)
}

// Chat отправляет prompt в AI Studio Playground под выбранной моделью.
func (s *Service) Chat(ctx context.Context, model, prompt string) (string, error) {
	cookie := s.Cookie(ctx)
	if cookie == "" {
		return "", ErrNotConfigured
	}
	if strings.TrimSpace(prompt) == "" {
		return "", errors.New("пустой запрос")
	}
	return s.bridge.Chat(ctx, cookie, strings.TrimSpace(model), prompt)
}

// Handler — внутренний OpenAI-совместимый эндпоинт источника
// (/ai-studio/v1/models, /ai-studio/v1/chat/completions). Доступ только с
// локальным proxy-токеном (роутер передаёт его как ключ источника).
func (s *Service) Handler() http.Handler { return http.HandlerFunc(s.serveHTTP) }

func (s *Service) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.authorized(r) {
		writeOpenAIError(w, http.StatusUnauthorized, "invalid or missing local proxy token", "auth_error")
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/ai-studio/v1")
	switch {
	case r.Method == http.MethodGet && sub == "/models":
		s.handleModels(w, r)
	case r.Method == http.MethodPost && sub == "/chat/completions":
		s.handleChat(w, r)
	default:
		writeOpenAIError(w, http.StatusNotFound, "AI Studio endpoint не найден: "+r.URL.Path, "not_found")
	}
}

func (s *Service) authorized(r *http.Request) bool {
	token := s.tokenFn()
	if token == "" {
		return false
	}
	got := ""
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
		got = strings.TrimPrefix(a, "Bearer ")
	}
	if got == "" {
		got = r.Header.Get("X-Api-Key")
	}
	if got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
}

func (s *Service) handleModels(w http.ResponseWriter, r *http.Request) {
	models := s.savedModels(r.Context())
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{
			"id": m.ID, "object": "model", "owned_by": "google-ai-studio", "name": m.DisplayName,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []ChatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
	Tools    []ToolDef     `json:"tools"`
}

func (s *Service) handleChat(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "не удалось прочитать тело запроса", "invalid_request_error")
		return
	}
	var req chatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "некорректный JSON запроса", "invalid_request_error")
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	if req.Model == "" {
		writeOpenAIError(w, http.StatusBadRequest, "в запросе не указана модель (поле model)", "invalid_request_error")
		return
	}
	prompt := BuildRequestPrompt(req.Messages, req.Tools)
	if strings.TrimSpace(prompt) == "" {
		writeOpenAIError(w, http.StatusBadRequest, "пустой список сообщений", "invalid_request_error")
		return
	}
	text, err := s.Chat(r.Context(), req.Model, prompt)
	if err != nil {
		s.writeChatError(w, err)
		return
	}
	created := time.Now().Unix()
	id := fmt.Sprintf("chatcmpl-aistudio-%d", created)

	// Режим инструментов: модель могла ответить JSON-вызовом(ами).
	if len(req.Tools) > 0 {
		if calls, ok := ParseToolCalls(text); ok {
			oaCalls := make([]map[string]any, 0, len(calls))
			for _, c := range calls {
				oaCalls = append(oaCalls, map[string]any{
					"id":   crypto.RandomID("call_"),
					"type": "function",
					"function": map[string]any{
						"name":      c.Name,
						"arguments": c.Args,
					},
				})
			}
			if req.Stream {
				s.writeToolCallStream(w, id, req.Model, oaCalls, created, prompt, text)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"id": id, "object": "chat.completion", "created": created, "model": req.Model,
				"choices": []map[string]any{{
					"index":         0,
					"message":       map[string]any{"role": "assistant", "content": nil, "tool_calls": oaCalls},
					"finish_reason": "tool_calls",
				}},
				"usage": estimateUsage(prompt, text),
			})
			return
		}
	}

	if req.Stream {
		s.writeChatStream(w, id, req.Model, text, created)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "object": "chat.completion", "created": created, "model": req.Model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       map[string]any{"role": "assistant", "content": text},
			"finish_reason": "stop",
		}},
		"usage": estimateUsage(prompt, text),
	})
}

func (s *Service) writeChatError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotConfigured):
		writeOpenAIError(w, http.StatusServiceUnavailable, err.Error(), "not_configured")
	case errors.Is(err, ErrSessionInvalid), errors.Is(err, ErrNotLoggedIn):
		writeOpenAIError(w, http.StatusForbidden, err.Error(), "auth_error")
	case errors.Is(err, ErrNoChrome):
		writeOpenAIError(w, http.StatusServiceUnavailable, err.Error(), "chrome_not_found")
	case errors.Is(err, ErrChatTimeout):
		writeOpenAIError(w, http.StatusGatewayTimeout, err.Error(), "timeout")
	default:
		var se *UpstreamStatusError
		if errors.As(err, &se) {
			st := se.Status
			if st < 400 || st > 599 {
				st = http.StatusBadGateway
			}
			writeOpenAIError(w, st, se.Error(), "upstream_error")
			return
		}
		if errors.Is(err, context.Canceled) {
			return
		}
		writeOpenAIError(w, http.StatusBadGateway, err.Error(), "upstream_error")
	}
}

func (s *Service) writeChatStream(w http.ResponseWriter, id, model, text string, created int64) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)
	emit := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	emit(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": text}, "finish_reason": nil}},
	})
	emit(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
		"usage":   estimateUsage("", text),
	})
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// writeToolCallStream отдаёт вызов инструмента(ов) в формате OpenAI
// stream-чанков: сначала role+tool_calls (id/name), затем аргументы, затем
// finish_reason=tool_calls и [DONE].
func (s *Service) writeToolCallStream(w http.ResponseWriter, id, model string, calls []map[string]any, created int64, prompt, text string) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)
	emit := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	heads := make([]map[string]any, 0, len(calls))
	args := make([]map[string]any, 0, len(calls))
	for i, c := range calls {
		fn, _ := c["function"].(map[string]any)
		heads = append(heads, map[string]any{
			"index": i, "id": c["id"], "type": "function",
			"function": map[string]any{"name": fn["name"], "arguments": ""},
		})
		args = append(args, map[string]any{
			"index": i, "function": map[string]any{"arguments": fn["arguments"]},
		})
	}
	emit(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{"role": "assistant", "content": nil, "tool_calls": heads}, "finish_reason": nil}},
	})
	emit(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{"tool_calls": args}, "finish_reason": nil}},
	})
	emit(map[string]any{
		"id": id, "object": "chat.completion.chunk", "created": created, "model": model,
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "tool_calls"}},
		"usage":   estimateUsage(prompt, text),
	})
	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func estimateUsage(prompt, completion string) map[string]any {
	pt := utf8.RuneCountInString(prompt)/4 + 1
	ct := utf8.RuneCountInString(completion)/4 + 1
	return map[string]any{"prompt_tokens": pt, "completion_tokens": ct, "total_tokens": pt + ct}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOpenAIError(w http.ResponseWriter, status int, msg, typ string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]any{"message": msg, "type": typ},
	})
}
