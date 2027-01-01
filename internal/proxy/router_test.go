package proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"ocpool/internal/storage"
)

func createRouterPool(t *testing.T, env *proxyEnv) *storage.Pool {
	t.Helper()
	p := &storage.Pool{
		ID: "router", Name: "OCPool Router", UpstreamBaseURL: "router://sources",
		ProviderID: "opencode-free-pool-router", Strategy: storage.StrategyRoundRobin,
		StickyTTLsec: 1800, MaxConcurrentPerKey: 1, MaxWaitExhaustedSec: 5,
		HedgeDelayMs: 100, Enabled: true,
	}
	if err := env.store.CreatePool(context.Background(), p); err != nil {
		t.Fatalf("create router pool: %v", err)
	}
	return p
}

func addSource(t *testing.T, env *proxyEnv, name, baseURL, apiKey string, models map[string]string, priority int) *storage.Source {
	t.Helper()
	pr := priority
	src, err := env.store.CreateSource(context.Background(), "router", storage.SourceInput{
		Name: name, BaseURL: baseURL, APIKey: apiKey, ModelMap: models, Priority: &pr,
	})
	if err != nil {
		t.Fatalf("create source %s: %v", name, err)
	}
	return src
}

func (e *proxyEnv) do(method, path, body string) (*http.Response, string) {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rd)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer local-token")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, string(b)
}

func (e *proxyEnv) sourceByID(id string) *storage.Source {
	e.t.Helper()
	src, err := e.store.GetSource(context.Background(), id)
	if err != nil {
		e.t.Fatalf("get source %s: %v", id, err)
	}
	return src
}

// /models пула-маршрутизатора — объединение карт моделей включённых источников.
func TestRouterModelsUnion(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	addSource(t, env, "A", "https://a.example/v1", "sk-a", map[string]string{
		"deepseek-v4.1-flash":     "deepseek/deepseek-v4.1-flash",
		"iceman-contributor-free": "iceman-contributor-free",
	}, 10)
	addSource(t, env, "B", "https://b.example/v1", "sk-b", map[string]string{
		"deepseek-v4.1-flash": "deepseek-v4.1-flash",
		"glm-5.3":             "z-ai/glm-5.3",
	}, 20)
	// Выключенный источник не участвует в выдаче моделей.
	off := false
	if _, err := env.store.CreateSource(context.Background(), "router", storage.SourceInput{
		Name: "C", BaseURL: "https://c.example/v1", APIKey: "sk-c",
		ModelMap: map[string]string{"disabled-model": "x"}, Enabled: &off,
	}); err != nil {
		t.Fatal(err)
	}

	resp, body := env.do(http.MethodGet, "/pool/router/v1/models", "")
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("не JSON: %v (%s)", err, body)
	}
	var ids []string
	for _, m := range list.Data {
		ids = append(ids, m.ID)
	}
	want := []string{"deepseek-v4.1-flash", "glm-5.3", "iceman-contributor-free"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("ids=%v, ожидалось %v", ids, want)
	}
}

// Автоматическое переключение: первый источник 429 → cooldown → ответ со второго;
// модель переписывается по карте источника; повторный запрос идёт сразу на второй.
func TestRouterAutoSwitchOnRateLimit(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	mockB := newMockUpstream(t)

	srcA := addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-src-a", map[string]string{
		"deepseek-v4.1-flash": "vendorA/deepseek",
	}, 10)
	srcB := addSource(t, env, "B", mockB.srv.URL+"/v1", "sk-src-b", map[string]string{
		"deepseek-v4.1-flash": "vendorB/deepseek",
	}, 20)

	env.mock.setBehavior("sk-src-a", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","message":"too many"}}`))
	})

	resp, body := env.post("/pool/router/v1/chat/completions", "", chatBody("deepseek-v4.1-flash", false))
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"content":"ok"`) {
		t.Fatalf("ожидался ответ второго источника: %s", body)
	}
	callsA := env.mock.getCalls()
	callsB := mockB.getCalls()
	if len(callsA) != 1 || len(callsB) != 1 {
		t.Fatalf("вызовы: A=%d B=%d", len(callsA), len(callsB))
	}
	if !strings.Contains(callsA[0].Body, `"vendorA/deepseek"`) {
		t.Fatalf("A должен получить upstream-модель vendorA/deepseek: %s", callsA[0].Body)
	}
	if !strings.Contains(callsB[0].Body, `"vendorB/deepseek"`) {
		t.Fatalf("B должен получить upstream-модель vendorB/deepseek: %s", callsB[0].Body)
	}
	if callsB[0].Key != "sk-src-b" {
		t.Fatalf("B должен получить ключ источника, получено %q", callsB[0].Key)
	}

	// Отказ 429 — пауза только пары «A + deepseek-v4.1-flash»: сам источник
	// остаётся ACTIVE с last_error (другие модели источника не должны страдать).
	gotA := env.sourceByID(srcA.ID)
	if gotA.State != storage.StateActive || gotA.LastError == nil || gotA.CooldownUntil != nil {
		t.Fatalf("источник A должен остаться ACTIVE с last_error: %+v", gotA)
	}
	until, cooling := env.handler.cooldownModelUntil(srcA.ID, "deepseek-v4.1-flash", time.Now())
	if !cooling {
		t.Fatalf("модель deepseek-v4.1-flash источника A должна получить cooldown")
	}
	if d := time.Until(until); d < 25*time.Second || d > 35*time.Second {
		t.Fatalf("cooldown модели A по Retry-After 30с не учтён: %v", d)
	}
	gotB := env.sourceByID(srcB.ID)
	if gotB.State != storage.StateActive || gotB.SuccessRequests != 1 || gotB.LastError != nil {
		t.Fatalf("источник B должен быть успешным: %+v", gotB)
	}

	// Повторный запрос: A в cooldown → сразу B, без нового вызова A.
	resp, body = env.post("/pool/router/v1/chat/completions", "", chatBody("deepseek-v4.1-flash", false))
	if resp.StatusCode != 200 {
		t.Fatalf("повтор: status=%d body=%s", resp.StatusCode, body)
	}
	if len(env.mock.getCalls()) != 1 {
		t.Fatalf("A не должен вызываться в cooldown, вызовов A: %d", len(env.mock.getCalls()))
	}
	if len(mockB.getCalls()) != 2 {
		t.Fatalf("ожидалось 2 вызова B, было %d", len(mockB.getCalls()))
	}

	// Сброс cooldown A (как ручной reset источника в API: БД + память data plane) → снова приоритет A.
	if err := env.store.ResetSource(context.Background(), srcA.ID); err != nil {
		t.Fatal(err)
	}
	env.handler.ClearSourceCooldowns(srcA.ID)
	env.mock.setBehavior("sk-src-a", func(w http.ResponseWriter, r *http.Request, body []byte) {
		respondOK(w, r, body)
	})
	resp, body = env.post("/pool/router/v1/chat/completions", "", chatBody("deepseek-v4.1-flash", false))
	if resp.StatusCode != 200 {
		t.Fatalf("после reset: status=%d body=%s", resp.StatusCode, body)
	}
	if len(env.mock.getCalls()) != 2 {
		t.Fatalf("после reset должен снова вызываться A: %d", len(env.mock.getCalls()))
	}
	if len(mockB.getCalls()) != 2 {
		t.Fatalf("B не должен вызываться, пока A здоров: %d", len(mockB.getCalls()))
	}
}

// 401 источника → INVALID и переключение на следующий; далее INVALID пропускается.
func TestRouterInvalidSourceSkipped(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	mockB := newMockUpstream(t)
	srcA := addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-bad", map[string]string{"m": "m"}, 10)
	addSource(t, env, "B", mockB.srv.URL+"/v1", "sk-good", map[string]string{"m": "m"}, 20)
	env.mock.setBehavior("sk-bad", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid_api_key"}}`))
	})

	resp, body := env.post("/pool/router/v1/chat/completions", "", chatBody("m", false))
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if got := env.sourceByID(srcA.ID); got.State != storage.StateInvalid {
		t.Fatalf("источник с 401 должен стать INVALID: %s", got.State)
	}
	if len(mockB.getCalls()) != 1 {
		t.Fatalf("B должен обслужить запрос: %d", len(mockB.getCalls()))
	}
	// Второй запрос не должен снова биться в INVALID-источник.
	resp, _ = env.post("/pool/router/v1/chat/completions", "", chatBody("m", false))
	if resp.StatusCode != 200 {
		t.Fatalf("второй запрос status=%d", resp.StatusCode)
	}
	if len(env.mock.getCalls()) != 1 {
		t.Fatalf("INVALID-источник не должен вызываться повторно: %d", len(env.mock.getCalls()))
	}
}

// Все источники недоступны → ошибка клиенту, источники помечены cooldown.
func TestRouterAllSourcesFail(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	mockB := newMockUpstream(t)
	srcA := addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-a", map[string]string{"m": "m"}, 10)
	srcB := addSource(t, env, "B", mockB.srv.URL+"/v1", "sk-b", map[string]string{"m": "m"}, 20)
	env.mock.setBehavior("sk-a", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.WriteHeader(http.StatusBadGateway)
	})
	mockB.setBehavior("sk-b", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	resp, body := env.post("/pool/router/v1/chat/completions", "", chatBody("m", false))
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "все источники") || !strings.Contains(body, `"retries":2`) {
		t.Fatalf("ожидалось сообщение об исчерпании источников: %s", body)
	}
	for _, id := range []string{srcA.ID, srcB.ID} {
		got := env.sourceByID(id)
		if got.State != storage.StateActive || got.LastError == nil || got.CooldownUntil != nil {
			t.Fatalf("источник %s должен остаться ACTIVE с last_error: %+v", got.Name, got)
		}
		if _, cooling := env.handler.cooldownModelUntil(id, "m", time.Now()); !cooling {
			t.Fatalf("модель m источника %s должна быть в cooldown", got.Name)
		}
	}
	// Пока модель в cooldown, повторный запрос отклоняется сразу (503 + Retry-After),
	// без новых обращений к источникам.
	callsA, callsB := len(env.mock.getCalls()), len(mockB.getCalls())
	resp, body = env.post("/pool/router/v1/chat/completions", "", chatBody("m", false))
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "cooldown") {
		t.Fatalf("повтор в cooldown: status=%d body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatalf("ожидался заголовок Retry-After")
	}
	if len(env.mock.getCalls()) != callsA || len(mockB.getCalls()) != callsB {
		t.Fatalf("в cooldown источники не должны вызываться")
	}
}

// 429 Google с телом «Please retry in Ns» и строкой квоты «limit: N … per minute»:
// cooldown ставится только на эту модель, другие модели источника работают,
// а из тела выучиваются Retry-хинт и RPM-лимит.
func TestRouterModelScopedCooldownAndGoogleHints(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	srcA := addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-a", map[string]string{
		"gemini-x": "gemini-x",
		"gemini-y": "gemini-y",
	}, 10)
	env.mock.setBehavior("sk-a", func(w http.ResponseWriter, r *http.Request, body []byte) {
		if strings.Contains(string(body), `"gemini-x"`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`[{"error":{"code":429,"message":"You exceeded your current quota.\n* Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 15, model: gemini-x, description: Generate content requests per minute limit exceeded on Free Tier.\nPlease retry in 17.5s."}}]`))
			return
		}
		respondOK(w, r, body)
	})

	// gemini-x → 429 от единственного источника; клиенту уходит 429.
	resp, body := env.post("/pool/router/v1/chat/completions", "", chatBody("gemini-x", false))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	// Cooldown — по Retry-хинту из тела (17.5s), а не дефолтные 60с.
	until, cooling := env.handler.cooldownModelUntil(srcA.ID, "gemini-x", time.Now())
	if !cooling {
		t.Fatal("gemini-x должен получить cooldown")
	}
	if d := time.Until(until); d < 15*time.Second || d > 20*time.Second {
		t.Fatalf("ожидался cooldown ~17.5s из тела 429, получилось %v", d)
	}
	if rpm := env.handler.modelRPMLimit(srcA.ID, "gemini-x"); rpm != 15 {
		t.Fatalf("ожидался выученный RPM 15, получилось %d", rpm)
	}
	// Источник в БД остаётся ACTIVE с last_error (cooldown — только у модели).
	got := env.sourceByID(srcA.ID)
	if got.State != storage.StateActive || got.LastError == nil || got.CooldownUntil != nil {
		t.Fatalf("источник должен остаться ACTIVE с last_error: %+v", got)
	}
	// Другая модель того же источника работает: cooldown не на весь источник.
	resp, body = env.post("/pool/router/v1/chat/completions", "", chatBody("gemini-y", false))
	if resp.StatusCode != 200 || !strings.Contains(body, `"ok"`) {
		t.Fatalf("gemini-y должен работать: status=%d body=%s", resp.StatusCode, body)
	}
	// Повтор gemini-x, пока он в cooldown → 503 с Retry-After, без вызова upstream.
	calls := len(env.mock.getCalls())
	resp, body = env.post("/pool/router/v1/chat/completions", "", chatBody("gemini-x", false))
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "cooldown") {
		t.Fatalf("ожидался 503 в cooldown: status=%d body=%s", resp.StatusCode, body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatalf("ожидался заголовок Retry-After")
	}
	if len(env.mock.getCalls()) != calls {
		t.Fatalf("upstream не должен вызываться, пока модель в cooldown")
	}
	// Ручной сброс источника снимает cooldown его моделей → запрос снова доходит до upstream.
	env.handler.ClearSourceCooldowns(srcA.ID)
	resp, _ = env.post("/pool/router/v1/chat/completions", "", chatBody("gemini-x", false))
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("после сброса запрос должен снова дойти до upstream (429), status=%d", resp.StatusCode)
	}
	if len(env.mock.getCalls()) != calls+1 {
		t.Fatalf("после сброса ожидался новый вызов upstream: %d vs %d", len(env.mock.getCalls()), calls+1)
	}
}

// RPM-пейсинг: после выученного лимита (1 запрос в окно) второй запрос ждёт
// освобождения слота и не приводит к 429.
func TestRouterModelRPMPacing(t *testing.T) {
	old := modelRateWindow
	modelRateWindow = 200 * time.Millisecond
	t.Cleanup(func() { modelRateWindow = old })

	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	srcA := addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-a", map[string]string{"m": "m"}, 10)

	// Учим лимит: 1 запрос на окно (например, из 429-ответа Google).
	env.handler.setModelRPMLimit(srcA.ID, "m", 1)
	resp, body := env.post("/pool/router/v1/chat/completions", "", chatBody("m", false))
	if resp.StatusCode != 200 {
		t.Fatalf("первый запрос: status=%d body=%s", resp.StatusCode, body)
	}
	start := time.Now()
	resp, body = env.post("/pool/router/v1/chat/completions", "", chatBody("m", false))
	elapsed := time.Since(start)
	if resp.StatusCode != 200 {
		t.Fatalf("второй запрос: status=%d body=%s", resp.StatusCode, body)
	}
	if elapsed < 150*time.Millisecond {
		t.Fatalf("второй запрос должен ждать окно RPM (~200мс), прошло %v", elapsed)
	}
	if len(env.mock.getCalls()) != 2 {
		t.Fatalf("ожидалось 2 вызова upstream, было %d", len(env.mock.getCalls()))
	}
}

// Неизвестная модель → 503 no_source, без обращений к источникам.
func TestRouterUnknownModel(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-a", map[string]string{"known": "known"}, 10)
	resp, body := env.post("/pool/router/v1/chat/completions", "", chatBody("unknown-model", false))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "no_source") {
		t.Fatalf("ожидался no_source: %s", body)
	}
	if len(env.mock.getCalls()) != 0 {
		t.Fatalf("upstream не должен вызываться: %d", len(env.mock.getCalls()))
	}
}

// Обычный 400 источника — клиентская ошибка: отдаётся клиенту без переключения.
func TestRouterClient400NotSwitched(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	mockB := newMockUpstream(t)
	addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-a", map[string]string{"m": "m"}, 10)
	addSource(t, env, "B", mockB.srv.URL+"/v1", "sk-b", map[string]string{"m": "m"}, 20)
	env.mock.setBehavior("sk-a", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"bad param"}}`))
	})
	resp, body := env.post("/pool/router/v1/chat/completions", "", chatBody("m", false))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "bad param") {
		t.Fatalf("тело ошибки должно дойти до клиента: %s", body)
	}
	if len(mockB.getCalls()) != 0 {
		t.Fatalf("обычный 400 не должен переключать источник: %d", len(mockB.getCalls()))
	}
}

// /messages и /responses также маршрутизируются с переписыванием модели.
func TestRouterMessagesAndResponses(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	createRouterPool(t, env)
	addSource(t, env, "A", env.mock.srv.URL+"/v1", "sk-a", map[string]string{
		"claude-x": "vendor/claude-x",
		"gpt-x":    "vendor/gpt-x",
	}, 10)

	resp, body := env.post("/pool/router/v1/messages", "", `{"model":"claude-x","max_tokens":8,"messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("messages: status=%d body=%s", resp.StatusCode, body)
	}
	resp, body = env.post("/pool/router/v1/responses", "", `{"model":"gpt-x","input":"hi"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("responses: status=%d body=%s", resp.StatusCode, body)
	}
	calls := env.mock.getCalls()
	if len(calls) != 2 {
		t.Fatalf("вызовов: %d", len(calls))
	}
	if !strings.Contains(calls[0].Body, `"vendor/claude-x"`) || !strings.Contains(calls[1].Body, `"vendor/gpt-x"`) {
		t.Fatalf("модели не переписаны: %s | %s", calls[0].Body, calls[1].Body)
	}

	// Неподдерживаемый путь и GET без тела — явные ошибки.
	if resp, _ = env.do(http.MethodGet, "/pool/router/v1/responses/resp_1", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /responses/{id} → %d", resp.StatusCode)
	}
	if resp, _ = env.do(http.MethodGet, "/pool/router/v1/responses", ""); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /responses без тела → %d", resp.StatusCode)
	}
}
