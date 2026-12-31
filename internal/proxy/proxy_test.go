package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/netstack"
	"ocpool/internal/rotator"
	"ocpool/internal/storage"
)

type mockCall struct {
	Key       string
	Session   string
	UserAgent string
	Auth      string
	XAPIKey   string
	Path      string
	Body      string
	Canceled  bool
}

type mockBehavior func(w http.ResponseWriter, r *http.Request, body []byte)

type mockUpstream struct {
	srv *httptest.Server

	mu       sync.Mutex
	calls    []mockCall
	times    map[string][]time.Time
	limit    int // RPM per key (0 = без лимита)
	behavior map[string]mockBehavior
	rate429  int64
}

func newMockUpstream(t *testing.T) *mockUpstream {
	t.Helper()
	m := &mockUpstream{times: map[string][]time.Time{}, behavior: map[string]mockBehavior{}}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *mockUpstream) setBehavior(key string, b mockBehavior) {
	m.mu.Lock()
	m.behavior[key] = b
	m.mu.Unlock()
}

func (m *mockUpstream) setLimit(n int) {
	m.mu.Lock()
	m.limit = n
	m.mu.Unlock()
}

func (m *mockUpstream) getCalls() []mockCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mockCall(nil), m.calls...)
}

func (m *mockUpstream) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	call := mockCall{
		Key: key, Session: r.Header.Get("X-Opencode-Session"),
		UserAgent: r.Header.Get("User-Agent"),
		Auth:      r.Header.Get("Authorization"), XAPIKey: r.Header.Get("X-Api-Key"),
		Path: r.URL.Path, Body: string(body),
	}

	m.mu.Lock()
	m.calls = append(m.calls, call)
	limit := m.limit
	var exceeded bool
	if limit > 0 {
		now := time.Now()
		cut := now.Add(-60 * time.Second)
		var fresh []time.Time
		for _, ts := range m.times[key] {
			if ts.After(cut) {
				fresh = append(fresh, ts)
			}
		}
		if len(fresh) >= limit {
			exceeded = true
		} else {
			fresh = append(fresh, now)
		}
		m.times[key] = fresh
	}
	beh := m.behavior[key]
	m.mu.Unlock()

	if beh != nil {
		beh(w, r, body)
		return
	}
	if exceeded {
		atomic.AddInt64(&m.rate429, 1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded","type":"rate_limit_error"}}`))
		return
	}
	respondOK(w, r, body)
}

func respondOK(w http.ResponseWriter, r *http.Request, body []byte) {
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	if stream, _ := req["stream"].(bool); stream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		f, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"id\":\"1\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
		if f != nil {
			f.Flush()
		}
		fmt.Fprint(w, "data: {\"id\":\"1\",\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
		if f != nil {
			f.Flush()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, _ = w.Write([]byte(`{"id":"1","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`))
}

type proxyEnv struct {
	t        *testing.T
	mock     *mockUpstream
	store    *storage.Store
	engine   *rotator.Engine
	handler  *Handler
	srv      *httptest.Server
	accounts []*storage.Account
	pool     *storage.Pool
}

type envOpts struct {
	poolMut  func(*storage.Pool)
	accounts []string
	idle     time.Duration
	hedge    bool
}

func newProxyEnv(t *testing.T, opts envOpts) *proxyEnv {
	t.Helper()
	env := &proxyEnv{t: t}
	env.mock = newMockUpstream(t)

	dir := t.TempDir()
	c, err := crypto.LoadOrCreateMasterKey(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := storage.Open(filepath.Join(dir, "db"), c)
	if err != nil {
		t.Fatal(err)
	}
	env.store = st
	t.Cleanup(func() { _ = st.Close() })

	pool := &storage.Pool{
		ID: "go", Name: "OpenCode Go", UpstreamBaseURL: env.mock.srv.URL + "/v1",
		ProviderID: "opencode-free-pool", Strategy: storage.StrategyBurstSticky,
		StickyTTLsec: 1800, MaxConcurrentPerKey: 1, MaxWaitExhaustedSec: 1,
		HedgeDelayMs: 100, PrewarmConnections: false, IsDefault: true, Enabled: true,
	}
	if opts.poolMut != nil {
		opts.poolMut(pool)
	}
	if err := st.CreatePool(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	env.pool = pool

	keys := opts.accounts
	if len(keys) == 0 {
		keys = []string{"sk-key-1", "sk-key-2"}
	}
	for _, k := range keys {
		a, err := st.CreateAccount(context.Background(), storage.AccountInput{PoolID: "go", Label: k, APIKey: k})
		if err != nil {
			t.Fatal(err)
		}
		env.accounts = append(env.accounts, a)
	}

	hub := events.NewHub()
	engine, err := rotator.NewEngine(context.Background(), st, hub, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.engine = engine
	t.Cleanup(engine.Close)

	idle := opts.idle
	if idle <= 0 {
		idle = 2 * time.Second
	}
	env.handler = New(Options{
		Store: st, Engine: engine, Net: netstack.NewManager(false), Hub: hub,
		LocalToken: "local-token", DualAuth: true, StreamIdle: idle,
		HedgeEnabled: opts.hedge, HedgeDelay: 100 * time.Millisecond,
	})
	env.srv = httptest.NewServer(env.handler)
	t.Cleanup(env.srv.Close)
	return env
}

func (e *proxyEnv) post(path, session, body string) (*http.Response, string) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.srv.URL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer local-token")
	req.Header.Set("User-Agent", "Go-http-client/1.1")
	if session != "" {
		req.Header.Set("X-Opencode-Session", session)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatalf("POST %s: %v", path, err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, string(b)
}

func chatBody(model string, stream bool) string {
	if stream {
		return fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"hello"}]}`, model)
	}
	return fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello"}]}`, model)
}

func (e *proxyEnv) accountState(id string) string {
	e.t.Helper()
	a, err := e.store.GetAccount(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return a.State
}

// Pre-stream 429 на первом ключе -> прозрачный повтор на втором.
func TestFailoverOn429PreStream(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	firstKey := env.accounts[0].APIKey
	env.mock.setBehavior(firstKey, func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"too many","type":"rate_limit_error"}}`))
	})

	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, `"content":"ok"`) {
		t.Fatalf("unexpected body: %s", body)
	}
	calls := env.mock.getCalls()
	if len(calls) < 2 {
		t.Fatalf("ожидалось >=2 попыток, было %d", len(calls))
	}
	if calls[0].Key == calls[1].Key {
		t.Fatal("повтор должен уйти на другой ключ")
	}
	if st := env.accountState(env.accounts[0].ID); st != storage.StateCooldownRate {
		t.Fatalf("первый ключ должен уйти в COOLDOWN_RATE_LIMIT, получено %s", st)
	}
	if env.engine.Metrics().FailoverRescues.Load() == 0 {
		t.Fatal("failover-спасение должно увеличивать счётчик FailoverRescues")
	}
}

// 403 FreeTierError не помечает ключ INVALID.
func TestFreeTierBlockNotInvalid(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	firstKey := env.accounts[0].APIKey
	env.mock.setBehavior(firstKey, func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"type":"FreeTierError","message":"free tier blocked"}}`))
	})
	resp, _ := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	st := env.accountState(env.accounts[0].ID)
	if st != storage.StateCooldownFreeTier {
		t.Fatalf("ожидался COOLDOWN_FREE_TIER_BLOCK, получено %s", st)
	}
	if st == storage.StateInvalid {
		t.Fatal("403 FreeTierError не должен помечать ключ INVALID")
	}
}

// SSE 200 OK с ошибкой в первом чанке прозрачно перекидывается на другой ключ.
func TestFirstSSEChunkErrorFailover(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	firstKey := env.accounts[0].APIKey
	env.mock.setBehavior(firstKey, func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"rate_limit_error\",\"message\":\"chunk fail\"}}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	})

	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", true))
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if strings.Contains(body, "chunk fail") || strings.Contains(body, `"type":"error"`) {
		t.Fatalf("ошибочный первый чанк не должен дойти до клиента: %s", body)
	}
	if !strings.Contains(body, `"content":"hi"`) || !strings.Contains(body, "[DONE]") {
		t.Fatalf("клиент должен получить чистый поток второго ключа: %s", body)
	}
	calls := env.mock.getCalls()
	if len(calls) < 2 || calls[0].Key == calls[1].Key {
		t.Fatalf("должен быть повтор на другом ключе: %+v", calls)
	}
	st := env.accountState(env.accounts[0].ID)
	if st != storage.StateCooldownRate {
		t.Fatalf("ключ с ошибочным чанком должен уйти в cooldown, получено %s", st)
	}
}

// Сессии: разные и стабильные для каждого ключа, валидный 12-hex таймстемп.
func TestSessionIsolationAcrossKeys(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	raw := fmt.Sprintf("ses_%012x%s", time.Now().UnixMilli(), strings.Repeat("0", 32))
	for i := 0; i < 4; i++ {
		resp, _ := env.post("/pool/go/v1/chat/completions", raw, chatBody("gpt-4o", false))
		if resp.StatusCode != 200 {
			t.Fatalf("status=%d", resp.StatusCode)
		}
		// Разводим ключи вручную: после каждого запроса инвалидируем привязку сессии
		// через новый ключ в заголовке (эмулируем переключение сессии).
	}
	calls := env.mock.getCalls()
	byKey := map[string]string{}
	for _, c := range calls {
		if c.Session == "" {
			t.Fatal("x-opencode-session не должен быть пустым")
		}
		if _, ok := crypto.ParseSessionTimestamp(c.Session, time.Now()); !ok {
			t.Fatalf("невалидный префикс сессии: %s", c.Session)
		}
		if prev, ok := byKey[c.Key]; ok && prev != c.Session {
			t.Fatalf("сессия нестабильна внутри ключа %s: %s vs %s", c.Key, prev, c.Session)
		}
		byKey[c.Key] = c.Session
	}
	// Эмулируем запрос ко второму ключу напрямую, чтобы проверить различие ID.
	sel1 := env.accounts[0]
	sel2 := env.accounts[1]
	id1 := crypto.DeriveSessionID(raw, sel1.ID, env.engine.Salt(), time.Now())
	id2 := crypto.DeriveSessionID(raw, sel2.ID, env.engine.Salt(), time.Now())
	if id1 == id2 {
		t.Fatal("сессии разных аккаунтов должны различаться")
	}
	if len(byKey) < 1 {
		t.Fatal("нет вызовов upstream")
	}
}

// Заголовки: dual auth, валидный UA, include_usage только для chat/completions.
func TestHeadersAndIncludeUsage(t *testing.T) {
	env := newProxyEnv(t, envOpts{accounts: []string{"sk-only"}})

	// 1. chat/completions stream:true -> include_usage + валидный UA + dual auth.
	resp, _ := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", true))
	if resp.StatusCode != 200 {
		t.Fatalf("chat status=%d", resp.StatusCode)
	}
	calls := env.mock.getCalls()
	c := calls[len(calls)-1]
	if c.XAPIKey == "" || c.Auth != "Bearer "+c.XAPIKey {
		t.Fatalf("dual auth не передан: auth=%q x-api-key=%q", c.Auth, c.XAPIKey)
	}
	if c.Key != "sk-only" {
		t.Fatalf("upstream должен видеть реальный ключ, а не локальный токен: %q", c.Key)
	}
	if c.UserAgent == "Go-http-client/1.1" || !strings.Contains(c.UserAgent, "opencode/") {
		t.Fatalf("User-Agent должен быть заменён на валидный semver: %q", c.UserAgent)
	}
	var chatReq map[string]any
	_ = json.Unmarshal([]byte(c.Body), &chatReq)
	so, _ := chatReq["stream_options"].(map[string]any)
	if so == nil || so["include_usage"] != true {
		t.Fatalf("stream_options.include_usage не внедрён: %s", c.Body)
	}

	// 2. /messages — тело не модифицируется.
	msgsBody := `{"model":"claude","stream":true,"max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`
	resp, _ = env.post("/pool/go/v1/messages", "", msgsBody)
	if resp.StatusCode != 200 {
		t.Fatalf("messages status=%d", resp.StatusCode)
	}
	calls = env.mock.getCalls()
	c = calls[len(calls)-1]
	if c.Body != msgsBody {
		t.Fatalf("тело /messages не должно изменяться:\n got: %s\nwant: %s", c.Body, msgsBody)
	}

	// 3. /responses — тело не модифицируется.
	respBody := `{"model":"gpt-5","stream":true,"input":"hi"}`
	resp, _ = env.post("/pool/go/v1/responses", "", respBody)
	if resp.StatusCode != 200 {
		t.Fatalf("responses status=%d", resp.StatusCode)
	}
	calls = env.mock.getCalls()
	c = calls[len(calls)-1]
	if c.Body != respBody {
		t.Fatalf("тело /responses не должно изменяться: %s", c.Body)
	}
}

// Зависший SSE-стрим прерывается по Per-Chunk Idle Timeout.
func TestSSEIdleTimeout(t *testing.T) {
	env := newProxyEnv(t, envOpts{accounts: []string{"sk-idle"}, idle: 250 * time.Millisecond})
	env.mock.setBehavior("sk-idle", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// «Молчащий» сервер: ждём, пока прокси отменит контекст.
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})

	start := time.Now()
	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", true))
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("стрим завис дольше idle-таймаута: %v", elapsed)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if !strings.Contains(body, "first") {
		t.Fatalf("первый чанк должен дойти до клиента: %s", body)
	}
	// Даём асинхронному ReportFailure записать состояние.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if env.accountState(env.accounts[0].ID) == storage.StateCooldownTransient {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("ключ должен получить transient-штраф, состояние %s", env.accountState(env.accounts[0].ID))
}

// «Турбо-дубль»: медленный первый ключ проигрывает быстрому второму и отменяется.
func TestHedgeWinsOnFastSecondKey(t *testing.T) {
	env := newProxyEnv(t, envOpts{
		accounts: []string{"sk-slow", "sk-fast"},
		hedge:    true,
		poolMut: func(p *storage.Pool) {
			p.HedgeEnabled = true
			p.HedgeDelayMs = 100
		},
	})
	var slowCanceled atomic.Bool
	env.mock.setBehavior("sk-slow", func(w http.ResponseWriter, r *http.Request, body []byte) {
		select {
		case <-r.Context().Done():
			slowCanceled.Store(true)
			return
		case <-time.After(1200 * time.Millisecond):
		}
		respondOK(w, r, body)
	})
	env.mock.setBehavior("sk-fast", func(w http.ResponseWriter, r *http.Request, body []byte) {
		respondOK(w, r, body)
	})

	start := time.Now()
	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
	elapsed := time.Since(start)
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if elapsed > 700*time.Millisecond {
		t.Fatalf("hedge должен был выиграть быстро, elapsed=%v", elapsed)
	}
	calls := env.mock.getCalls()
	var sawSlow, sawFast bool
	for _, c := range calls {
		if c.Key == "sk-slow" {
			sawSlow = true
		}
		if c.Key == "sk-fast" {
			sawFast = true
		}
	}
	if !sawSlow || !sawFast {
		t.Fatalf("ожидались запросы к обоим ключам: slow=%v fast=%v", sawSlow, sawFast)
	}
	// Ждём отмену медленного запроса.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && !slowCanceled.Load() {
		time.Sleep(20 * time.Millisecond)
	}
	if !slowCanceled.Load() {
		t.Fatal("запрос к медленному ключу должен быть отменён после победы дубля")
	}
	if env.engine.Metrics().HedgeWins.Load() == 0 {
		t.Fatal("HedgeWins должен инкрементироваться")
	}
}

// 5 ключей × 3 RPM: пул стабильно держит 15 RPM без единого 429 от upstream.
func TestRPM15Across5KeysNo429(t *testing.T) {
	env := newProxyEnv(t, envOpts{
		accounts: []string{"sk-1", "sk-2", "sk-3", "sk-4", "sk-5"},
		poolMut: func(p *storage.Pool) {
			p.RPMSoftLimitDefault = 3
			p.MaxWaitExhaustedSec = 1
		},
	})
	env.mock.setLimit(3)

	for i := 0; i < 15; i++ {
		resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
		if resp.StatusCode != 200 {
			t.Fatalf("запрос %d: status=%d body=%s", i, resp.StatusCode, body)
		}
	}
	if got := atomic.LoadInt64(&env.mock.rate429); got != 0 {
		t.Fatalf("upstream вернул %d холостых 429 (ожидалось 0)", got)
	}
	if env.engine.Metrics().Saved429.Load() == 0 {
		t.Fatal("должны быть зафиксированы упреждающие паузы")
	}
	// 16-й запрос в том же окне: ключи на SOFT_RPM_PAUSED -> исчерпание.
	start := time.Now()
	resp, _ := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
	if resp.StatusCode == 200 {
		t.Fatal("16-й запрос в окне не должен обслуживаться")
	}
	if time.Since(start) < 700*time.Millisecond {
		t.Fatal("должно было отработать ожидание max_wait_exhausted")
	}
}

// Не-ретраибельный 400 пробрасывается клиенту без повтора.
func TestNonRetryable400Forwarded(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	env.mock.setBehavior("sk-key-1", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"bad request"}}`))
	})
	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
	if resp.StatusCode != 400 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "bad request") {
		t.Fatalf("тело ошибки должно быть передано клиенту: %s", body)
	}
	if len(env.mock.getCalls()) != 1 {
		t.Fatalf("400 не должен ретраиться, вызовов: %d", len(env.mock.getCalls()))
	}
}

// Usage извлекается из SSE-потока и попадает в счётчики.
func TestUsageAccounting(t *testing.T) {
	env := newProxyEnv(t, envOpts{accounts: []string{"sk-usage"}})
	resp, _ := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", true))
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a, _ := env.store.GetAccount(context.Background(), env.accounts[0].ID)
		if a.TotalPromptTokens == 7 && a.TotalCompletionTok == 3 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	a, _ := env.store.GetAccount(context.Background(), env.accounts[0].ID)
	t.Fatalf("usage не учтён: prompt=%d completion=%d", a.TotalPromptTokens, a.TotalCompletionTok)
}

// Конкурентная нагрузка: 50 горутин, ни одной ошибки клиента.
func TestConcurrentRequests(t *testing.T) {
	env := newProxyEnv(t, envOpts{
		accounts: []string{"sk-1", "sk-2", "sk-3", "sk-4", "sk-5"},
		poolMut: func(p *storage.Pool) {
			p.MaxConcurrentPerKey = 2
			p.MaxWaitExhaustedSec = 3
		},
	})
	env.mock.setLimit(1000)
	const n = 50
	var wg sync.WaitGroup
	var failures atomic.Int64
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/pool/go/v1/chat/completions",
				strings.NewReader(chatBody("gpt-4o", false)))
			req.Header.Set("Authorization", "Bearer local-token")
			req.Header.Set("Content-Type", "application/json")
			client := &http.Client{Timeout: 30 * time.Second}
			resp, err := client.Do(req)
			if err != nil {
				failures.Add(1)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != 200 {
				failures.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if f := failures.Load(); f != 0 {
		t.Fatalf("ошибок клиента под нагрузкой: %d из %d", f, n)
	}
}

// OOM Guard: глобальный бюджет и pass-through при переполнении.
func TestBodyGuardLimits(t *testing.T) {
	g := newBodyGuard(100, 150)

	// 80 байт — буферизуется.
	b1, err := g.ReadBody(bytes.NewReader(bytes.Repeat([]byte("a"), 80)), 80)
	if err != nil {
		t.Fatal(err)
	}
	if b1.passThrough {
		t.Fatal("80 <= 100 должно буферизоваться")
	}
	if g.current.Load() != 80 {
		t.Fatalf("global=%d", g.current.Load())
	}
	// Ещё 80: 80+80 > 150 -> pass-through.
	b2, err := g.ReadBody(bytes.NewReader(bytes.Repeat([]byte("b"), 80)), 80)
	if err != nil {
		t.Fatal(err)
	}
	if !b2.passThrough {
		t.Fatal("при превышении глобального бюджета ожидался pass-through")
	}
	data, _ := io.ReadAll(b2.reader)
	if len(data) != 80 {
		t.Fatalf("pass-through reader потерял данные: %d", len(data))
	}
	// Освободили первый — снова можно буферизовать.
	b1.Release(g)
	if g.current.Load() != 0 {
		t.Fatalf("бюджет не освобождён: %d", g.current.Load())
	}
	b3, err := g.ReadBody(bytes.NewReader(bytes.Repeat([]byte("c"), 80)), 80)
	if err != nil {
		t.Fatal(err)
	}
	if b3.passThrough {
		t.Fatal("после освобождения бюджета тело должно буферизоваться")
	}
	b3.Release(g)

	// Тело больше per-request лимита -> pass-through без буферизации.
	b4, err := g.ReadBody(bytes.NewReader(bytes.Repeat([]byte("d"), 200)), 200)
	if err != nil {
		t.Fatal(err)
	}
	if !b4.passThrough {
		t.Fatal("тело > 16МБ/лимита должно идти pass-through")
	}
}

// /health отдаёт сводку без авторизации.
func TestHealthEndpoint(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	resp, err := http.Get(env.srv.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	var hr HealthResponse
	if err := json.NewDecoder(resp.Body).Decode(&hr); err != nil {
		t.Fatal(err)
	}
	if hr.Status != "ok" || hr.TotalAccounts != 2 {
		t.Fatalf("health=%+v", hr)
	}
	// Без токена data plane закрыт.
	req, _ := http.NewRequest(http.MethodPost, env.srv.URL+"/v1/chat/completions", strings.NewReader("{}"))
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != 401 {
		t.Fatalf("без токена ожидался 401, получено %d", resp2.StatusCode)
	}
}

// free-only пул: платная модель отклоняется локально (HTTP 400) без вызова
// upstream и без штрафа ключу; бесплатная модель (-free) проходит.
func TestFreeOnlyPoolRejectsPaidModel(t *testing.T) {
	env := newProxyEnv(t, envOpts{poolMut: func(p *storage.Pool) { p.FreeOnly = true }})

	do := func(method, path, body string, hdr map[string]string) (*http.Response, string) {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, env.srv.URL+path, rd)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer local-token")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(b)
	}

	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("deepseek-v4.1-flash", false))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("платная модель: status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "invalid_request_error") || !strings.Contains(body, "deepseek-v4.1-flash") {
		t.Fatalf("ожидалась ошибка invalid_request_error с именем модели: %s", body)
	}
	if n := len(env.mock.getCalls()); n != 0 {
		t.Fatalf("платная модель не должна доходить до upstream, вызовов: %d", n)
	}
	if st := env.accountState(env.accounts[0].ID); st != storage.StateActive {
		t.Fatalf("отказ free-only не должен штрафовать ключ, состояние %s", st)
	}

	// Дублирующийся ключ model: upstream-парсеры берут ПОСЛЕДНЕЕ значение,
	// guard обязан видеть то же самое (иначе платная модель просочилась бы).
	resp, body = env.post("/pool/go/v1/chat/completions", "",
		`{"model":"iceman-contributor-free","model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "deepseek-v4.1-flash") {
		t.Fatalf("дубль model: status=%d body=%s", resp.StatusCode, body)
	}
	// Нестроковый model отклоняется.
	if resp, body = env.post("/pool/go/v1/chat/completions", "", `{"model":123,"messages":[]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("нестроковый model: status=%d body=%s", resp.StatusCode, body)
	}
	// Запрос без модели тоже отклоняется.
	if resp, body = env.post("/pool/go/v1/chat/completions", "", `{"messages":[{"role":"user","content":"hi"}]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("без модели: status=%d body=%s", resp.StatusCode, body)
	}
	// Неподдерживаемый POST-эндпоинт в free-only пул не проходит.
	if resp, body = env.post("/pool/go/v1/embeddings", "", `{"model":"text-embedding-3-small","input":"x"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("embeddings: status=%d body=%s", resp.StatusCode, body)
	}
	// POST /models и точечный GET /models/{id} не проходят.
	if resp, body = do(http.MethodPost, "/pool/go/v1/models", `{"model":"x"}`, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST /models: status=%d body=%s", resp.StatusCode, body)
	}
	if resp, body = do(http.MethodGet, "/pool/go/v1/models/deepseek-v4.1-flash", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /models/{id}: status=%d body=%s", resp.StatusCode, body)
	}
	// Операции над конкретным ответом /responses/{id} и WebSocket /responses запрещены.
	if resp, body = do(http.MethodGet, "/pool/go/v1/responses/resp_123", "", nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /responses/{id}: status=%d body=%s", resp.StatusCode, body)
	}
	wsResp, wsBody := do(http.MethodGet, "/pool/go/v1/responses", "", map[string]string{
		"Connection":            "Upgrade",
		"Upgrade":               "websocket",
		"Sec-WebSocket-Version": "13",
		"Sec-WebSocket-Key":     "dGhlIHNhbXBsZSBub25jZQ==",
	})
	if wsResp.StatusCode != http.StatusBadRequest || !strings.Contains(wsBody, "WebSocket") {
		t.Fatalf("WS /responses: status=%d body=%s", wsResp.StatusCode, wsBody)
	}
	if n := len(env.mock.getCalls()); n != 0 {
		t.Fatalf("отклонённые free-only запросы не должны доходить до upstream, вызовов: %d", n)
	}

	// Бесплатная модель проходит как обычно (и это единственный вызов upstream).
	resp, body = env.post("/pool/go/v1/chat/completions", "", chatBody("iceman-contributor-free", false))
	if resp.StatusCode != 200 {
		t.Fatalf("free-модель: status=%d body=%s", resp.StatusCode, body)
	}
	if n := len(env.mock.getCalls()); n != 1 {
		t.Fatalf("ожидался 1 вызов upstream, было %d", n)
	}
}

// free-only пул: /messages отвечает 400 в формате Anthropic.
func TestFreeOnlyPoolAnthropicErrorShape(t *testing.T) {
	env := newProxyEnv(t, envOpts{poolMut: func(p *storage.Pool) { p.FreeOnly = true }})
	resp, body := env.post("/pool/go/v1/messages", "",
		`{"model":"claude-sonnet-4-5","max_tokens":10,"messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	var parsed struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("ответ не JSON: %v (%s)", err, body)
	}
	if parsed.Type != "error" || parsed.Error.Type != "invalid_request_error" {
		t.Fatalf("ожидался Anthropic-формат ошибки: %s", body)
	}
	if !strings.Contains(parsed.Error.Message, "claude-sonnet-4-5") {
		t.Fatalf("в сообщении должна быть модель: %s", parsed.Error.Message)
	}
	if n := len(env.mock.getCalls()); n != 0 {
		t.Fatalf("платная модель не должна доходить до upstream, вызовов: %d", n)
	}
}

// free-only пул: /models отдаёт только бесплатные модели и кэширует результат.
func TestFreeOnlyPoolFiltersModels(t *testing.T) {
	env := newProxyEnv(t, envOpts{
		accounts: []string{"sk-models"},
		poolMut:  func(p *storage.Pool) { p.FreeOnly = true },
	})
	upstreamBody := `{"object":"list","data":[{"id":"deepseek-v4.1-flash"},{"id":"iceman-contributor-free","name":"Iceman"},{"id":"beam-contributor"},{"id":"deepseek-v4.1-flash-free","name":"DS Free"}]}`
	env.mock.setBehavior("sk-models", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(upstreamBody))
	})

	getModels := func(path string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, env.srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer local-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("чтение тела /models (%s): %v", path, err)
		}
		if resp.ContentLength >= 0 && resp.ContentLength != int64(len(b)) {
			t.Fatalf("Content-Length=%d, тела прочитано %d", resp.ContentLength, len(b))
		}
		return resp, string(b)
	}

	checkFreeOnlyList := func(body string) {
		t.Helper()
		var list struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatalf("ответ /models не JSON: %v (%s)", err, body)
		}
		ids := make([]string, 0, len(list.Data))
		for _, m := range list.Data {
			ids = append(ids, m.ID)
		}
		if len(ids) != 2 || ids[0] != "iceman-contributor-free" || ids[1] != "deepseek-v4.1-flash-free" {
			t.Fatalf("ожидались только free-модели, получено %v", ids)
		}
	}

	resp, body := getModels("/pool/go/v1/models")
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	checkFreeOnlyList(body)

	// Второй запрос — из кэша, тоже отфильтрованный, без нового вызова upstream.
	resp2, body2 := getModels("/pool/go/v1/models")
	if resp2.StatusCode != 200 || resp2.Header.Get("X-OCPool-Cache") != "HIT" {
		t.Fatalf("ожидался кэш: status=%d cache=%q", resp2.StatusCode, resp2.Header.Get("X-OCPool-Cache"))
	}
	checkFreeOnlyList(body2)

	// /models/ (со слэшем) — тоже epModels, отдаётся из кэша и отфильтрован.
	respSlash, bodySlash := getModels("/pool/go/v1/models/")
	if respSlash.StatusCode != 200 || respSlash.Header.Get("X-OCPool-Cache") != "HIT" {
		t.Fatalf("/models/: status=%d cache=%q", respSlash.StatusCode, respSlash.Header.Get("X-OCPool-Cache"))
	}
	checkFreeOnlyList(bodySlash)
	if n := len(env.mock.getCalls()); n != 1 {
		t.Fatalf("ожидался 1 вызов upstream (кэш), было %d", n)
	}
}

// Кэш /models хранит сырой ответ upstream: переключение free_only сразу
// отражается на выдаче (без устаревания на 15 минут).
func TestModelsCacheReFiltersOnFreeOnlyToggle(t *testing.T) {
	env := newProxyEnv(t, envOpts{accounts: []string{"sk-models"}})
	upstreamBody := `{"object":"list","data":[{"id":"deepseek-v4.1-flash"},{"id":"iceman-contributor-free"}]}`
	env.mock.setBehavior("sk-models", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(upstreamBody))
	})
	getModels := func() string {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, env.srv.URL+"/pool/go/v1/models", nil)
		req.Header.Set("Authorization", "Bearer local-token")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("чтение /models: %v", err)
		}
		return string(b)
	}

	// 1. free_only=false: полный список (в т.ч. платная модель).
	if body := getModels(); !strings.Contains(body, "deepseek-v4.1-flash") {
		t.Fatalf("без free_only ожидался полный список: %s", body)
	}
	// 2. Включаем free_only — из того же кэша отдаётся отфильтрованный список.
	ctx := context.Background()
	p, err := env.store.GetPool(ctx, "go")
	if err != nil {
		t.Fatal(err)
	}
	p.FreeOnly = true
	if err := env.store.UpdatePool(ctx, p); err != nil {
		t.Fatal(err)
	}
	if body := getModels(); strings.Contains(body, `"deepseek-v4.1-flash"`) || !strings.Contains(body, "iceman-contributor-free") {
		t.Fatalf("после включения free_only кэш должен фильтроваться: %s", body)
	}
	// 3. Выключаем обратно — снова полный список из того же кэша.
	p.FreeOnly = false
	if err := env.store.UpdatePool(ctx, p); err != nil {
		t.Fatal(err)
	}
	if body := getModels(); !strings.Contains(body, `"deepseek-v4.1-flash"`) {
		t.Fatalf("после выключения free_only ожидался полный список: %s", body)
	}
	if n := len(env.mock.getCalls()); n != 1 {
		t.Fatalf("ожидался 1 вызов upstream (кэш), было %d", n)
	}
}

// 400 «trains on request data» — блокировка ключа/организации: запрос прозрачно
// уходит на другой ключ, а первый получает cooldown, а не отдаётся клиенту.
func TestPolicy400Failover(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	env.mock.setBehavior("sk-key-1", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Every provider serving this model trains on request data. Turn on \"Allow paid endpoints that train on request data\" at https://opencode.ai/console/org_x/settings/privacy#training to use it."}}`))
	})
	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("iceman-contributor-free", false))
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	calls := env.mock.getCalls()
	if len(calls) < 2 || calls[0].Key == calls[1].Key {
		t.Fatalf("ожидался повтор на другом ключе: %+v", calls)
	}
	if st := env.accountState(env.accounts[0].ID); st != storage.StateCooldownFreeTier {
		t.Fatalf("первый ключ должен получить COOLDOWN_FREE_TIER_BLOCK, получено %s", st)
	}
}

// Обычный 400 (даже со словами-маркерами в теле) — клиентская ошибка:
// отдаётся клиенту без повтора и НЕ переводит ключи в INVALID/cooldown.
func TestOrdinary400WithMarkersDoesNotFailover(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	env.mock.setBehavior("sk-key-1", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"model unauthorized-free not found: invalid token"}}`))
	})
	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("unauthorized-free", false))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "unauthorized-free") {
		t.Fatalf("тело 400 должно быть передано клиенту: %s", body)
	}
	if n := len(env.mock.getCalls()); n != 1 {
		t.Fatalf("обычный 400 не должен ретраиться, вызовов: %d", n)
	}
	for _, a := range env.accounts {
		if st := env.accountState(a.ID); st != storage.StateActive {
			t.Fatalf("ключ %s получил состояние %s, ожидался ACTIVE", a.Label, st)
		}
	}
}

// Обычный 400 с телом больше 64 КиБ передаётся клиенту целиком (без усечения).
func TestLarge400BodyForwardedIntact(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	big := strings.Repeat("e", 80<<10)
	env.mock.setBehavior("sk-key-1", func(w http.ResponseWriter, r *http.Request, body []byte) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(big))
	})
	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status=%d", resp.StatusCode)
	}
	if len(body) != len(big) {
		t.Fatalf("тело 400 усечено: получено %d из %d байт", len(body), len(big))
	}
	if n := len(env.mock.getCalls()); n != 1 {
		t.Fatalf("вызовов: %d", n)
	}
}

// Отключённый пул (enabled=false) не обслуживает запросы даже по явному /pool/{id}/v1.
func TestDisabledPoolRejected(t *testing.T) {
	env := newProxyEnv(t, envOpts{})
	ctx := context.Background()
	p, err := env.store.GetPool(ctx, "go")
	if err != nil {
		t.Fatal(err)
	}
	p.Enabled = false
	if err := env.store.UpdatePool(ctx, p); err != nil {
		t.Fatal(err)
	}
	env.engine.Invalidate("go")

	resp, body := env.post("/pool/go/v1/chat/completions", "", chatBody("gpt-4o", false))
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("отключённый пул: status=%d body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "pool_unavailable") || !strings.Contains(body, "отключ") {
		t.Fatalf("ожидалась ошибка pool_unavailable: %s", body)
	}
	if n := len(env.mock.getCalls()); n != 0 {
		t.Fatalf("отключённый пул не должен ходить в upstream, вызовов: %d", n)
	}
}
