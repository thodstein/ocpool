package storage

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ocpool/internal/crypto"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreateMasterKey(filepath.Join(dir, "master.key.dpapi"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := Open(filepath.Join(dir, "ocpool.db"), c)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func seedPool(t *testing.T, st *Store, id string) {
	t.Helper()
	ctx := context.Background()
	p := &Pool{
		ID: id, Name: id, UpstreamBaseURL: "https://example.com/v1",
		ProviderID: "prov-" + id, Strategy: StrategyBurstSticky,
		MaxConcurrentPerKey: 1, HedgeDelayMs: 4000, StickyTTLsec: 1800,
		MaxWaitExhaustedSec: 5, IsDefault: id == "go", Enabled: true,
	}
	if err := st.CreatePool(ctx, p); err != nil {
		t.Fatalf("create pool %s: %v", id, err)
	}
}

func TestPoolAndAccountCRUD(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "go")
	seedPool(t, st, "zen")

	acc, err := st.CreateAccount(ctx, AccountInput{PoolID: "go", Label: "a1", APIKey: "sk-key-1"})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	if acc.APIKey != "sk-key-1" {
		t.Fatal("ключ должен расшифровываться")
	}
	if acc.APIKeyMask == "" || acc.APIKeyHash == "" {
		t.Fatal("маска и хеш обязательны")
	}

	// Тот же ключ в том же пуле — дубликат.
	if _, err := st.CreateAccount(ctx, AccountInput{PoolID: "go", Label: "a1b", APIKey: "sk-key-1"}); err != ErrDuplicateKey {
		t.Fatalf("ожидался ErrDuplicateKey, получено %v", err)
	}
	// Тот же ключ в ДРУГОМ пуле разрешён (составной UNIQUE).
	if _, err := st.CreateAccount(ctx, AccountInput{PoolID: "zen", Label: "z1", APIKey: "sk-key-1"}); err != nil {
		t.Fatalf("ключ должен быть разрешён в другом пуле: %v", err)
	}

	got, err := st.GetAccount(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Label != "a1" || got.State != StateActive {
		t.Fatalf("unexpected account: %+v", got)
	}

	if err := st.SetAccountState(ctx, acc.ID, StateCooldownRate, ptrTimeT(time.Now().Add(time.Minute)), 1, "429", intPtr(429)); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetAccount(ctx, acc.ID)
	if got.State != StateCooldownRate || got.CooldownUntil == nil {
		t.Fatal("state not updated")
	}
	if err := st.ResetCooldown(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetAccount(ctx, acc.ID)
	if got.State != StateActive || got.CooldownUntil != nil {
		t.Fatal("reset cooldown failed")
	}

	if err := st.DeleteAccount(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetAccount(ctx, acc.ID); err != ErrNotFound {
		t.Fatal("account should be deleted")
	}
}

func intPtr(i int) *int { return &i }

func ptrTimeT(t time.Time) *time.Time { return &t }

func TestSettingsKV(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	if v, _ := st.GetSetting(ctx, "missing", "def"); v != "def" {
		t.Fatal("default not returned")
	}
	if err := st.SetSetting(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.GetSetting(ctx, "k", ""); v != "v" {
		t.Fatal("setting not persisted")
	}
	if err := st.SetSettings(ctx, map[string]string{"a": "1", "b": "2"}); err != nil {
		t.Fatal(err)
	}
	all, _ := st.GetAllSettings(ctx)
	if all["a"] != "1" || all["b"] != "2" || all["k"] != "v" {
		t.Fatalf("bad settings: %+v", all)
	}
}

func TestAsyncRecorderUnder100Goroutines(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "go")
	acc, err := st.CreateAccount(ctx, AccountInput{PoolID: "go", Label: "load", APIKey: "sk-load"})
	if err != nil {
		t.Fatal(err)
	}

	const goroutines = 100
	const perG = 20
	const total = goroutines * perG
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perG; i++ {
				st.Recorder().Record(RecordEvent{
					Log: &RequestLog{
						PoolID: "go", AccountID: &acc.ID, AccountLabel: strPtr("load"),
						HTTPStatus: 200, TTFBMs: intPtr(50 + i), TotalMs: intPtr(120),
						Model: strPtr("gpt-test"), Endpoint: strPtr("/chat/completions"),
					},
					Counters: &AccountCounters{AccountID: acc.ID, Total: 1, Success: 1},
				})
			}
		}(g)
	}
	wg.Wait()

	// Ждём флашер (батч 50 или 500мс) с запасом: под -race и нагрузкой один
	// батч может занимать сотни миллисекунд, 2000 записей — до десятков секунд.
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		logs, n, err := st.ListLogs(ctx, LogFilter{PoolID: "go", Limit: 1})
		if err == nil && n == int64(total) && len(logs) >= 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	_, count, err := st.ListLogs(ctx, LogFilter{PoolID: "go", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if count != int64(total) {
		t.Fatalf("ожидалось %d логов, получено %d (dropped=%d)", total, count, st.Recorder().DroppedCount())
	}
	got, err := st.GetAccount(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalRequests != int64(total) || got.SuccessRequests != int64(total) {
		t.Fatalf("счётчики: total=%d success=%d, ожидалось %d", got.TotalRequests, got.SuccessRequests, total)
	}
	if st.Recorder().DroppedCount() != 0 {
		t.Fatalf("буфер не должен переполняться: dropped=%d", st.Recorder().DroppedCount())
	}
}

func TestRecorderFlushesAndCounts(t *testing.T) {
	dir := t.TempDir()
	c, _ := crypto.LoadOrCreateMasterKey(filepath.Join(dir, "k"))
	dbPath := filepath.Join(dir, "db")
	st, err := Open(dbPath, c)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	seedPool(t, st, "go")
	acc, _ := st.CreateAccount(ctx, AccountInput{PoolID: "go", Label: "c", APIKey: "sk-c"})

	for i := 0; i < 120; i++ {
		st.Recorder().RecordLog(&RequestLog{PoolID: "go", HTTPStatus: 200, AccountID: &acc.ID})
	}
	// Даём флашеру время (батч 50 или 500мс).
	time.Sleep(1500 * time.Millisecond)

	logs, total, err := st.ListLogs(ctx, LogFilter{PoolID: "go", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if total != 120 || len(logs) != 120 {
		t.Fatalf("logs: total=%d len=%d", total, len(logs))
	}
	got, _ := st.GetAccount(ctx, acc.ID)
	if got.TotalRequests != 0 {
		// RecordLog не несёт счётчиков — это ожидаемо; проверяем отдельно.
	}

	// Счётчики через события с Counters.
	for i := 0; i < 30; i++ {
		st.Recorder().Record(RecordEvent{Counters: &AccountCounters{AccountID: acc.ID, Total: 1, Success: 1, PromptTokens: 10}})
	}
	time.Sleep(1200 * time.Millisecond)
	got, _ = st.GetAccount(ctx, acc.ID)
	if got.TotalRequests != 30 || got.SuccessRequests != 30 || got.TotalPromptTokens != 300 {
		t.Fatalf("counters not flushed: %+v", got)
	}

	// Prune не должен удалять свежие.
	n, err := st.PruneLogs(ctx, 14)
	if err != nil || n != 0 {
		t.Fatalf("prune fresh: n=%d err=%v", n, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateProxyAndAccountPreserveSecrets(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "go")

	// UpdateProxy обязан сохранять uri_enc (иначе NOT NULL constraint failed).
	p, err := st.CreateProxy(ctx, ProxyInput{Name: "p1", URI: "socks5://user:pass@1.2.3.4:1080"})
	if err != nil {
		t.Fatal(err)
	}
	port := 20801
	up, err := st.UpdateProxy(ctx, p.ID, UpdateProxyInput{LocalPort: &port})
	if err != nil {
		t.Fatalf("UpdateProxy: %v", err)
	}
	if up.LocalPort == nil || *up.LocalPort != 20801 {
		t.Fatalf("local_port не сохранён: %+v", up.LocalPort)
	}
	if up.URI != "socks5://user:pass@1.2.3.4:1080" {
		t.Fatalf("uri_enc повреждён: %q", up.URI)
	}
	// Обновление имени без URI тоже не должно ломать blob.
	name := "p1-renamed"
	up2, err := st.UpdateProxy(ctx, p.ID, UpdateProxyInput{Name: &name})
	if err != nil {
		t.Fatalf("UpdateProxy(name): %v", err)
	}
	if up2.Name != "p1-renamed" || up2.URI == "" || up2.LocalPort == nil {
		t.Fatalf("UpdateProxy(name) потерял поля: %+v", up2)
	}

	// UpdateAccount обязан сохранять api_key_enc при смене только состояния/метки.
	acc, err := st.CreateAccount(ctx, AccountInput{PoolID: "go", Label: "l1", APIKey: "sk-secret-key"})
	if err != nil {
		t.Fatal(err)
	}
	draining := StateDraining
	ua, err := st.UpdateAccount(ctx, acc.ID, UpdateAccountInput{State: &draining})
	if err != nil {
		t.Fatalf("UpdateAccount(state): %v", err)
	}
	if ua.State != StateDraining || ua.APIKey != "sk-secret-key" {
		t.Fatalf("UpdateAccount потерял ключ/состояние: state=%s keyEmpty=%v", ua.State, ua.APIKey == "")
	}
	label := "l1-renamed"
	ua2, err := st.UpdateAccount(ctx, acc.ID, UpdateAccountInput{Label: &label})
	if err != nil {
		t.Fatalf("UpdateAccount(label): %v", err)
	}
	if ua2.Label != "l1-renamed" || ua2.APIKey != "sk-secret-key" {
		t.Fatalf("UpdateAccount(label) потерял ключ: %q", ua2.APIKey)
	}
}

func TestBulkAccountsAndProxies(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "go")
	res, err := st.BulkCreateAccounts(ctx, "go", []BulkAccountLine{
		{Label: "one", Key: "sk-bulk-1"},
		{Label: "two", Key: "sk-bulk-2"},
		{Label: "dup", Key: "sk-bulk-1"},
		{Key: ""},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Created != 2 || res.Skipped != 1 {
		t.Fatalf("bulk result: %+v", res)
	}
	pCreated, pSkipped, errs := st.BulkCreateProxies(ctx, []string{
		"vless://u@h:443?security=reality#n1",
		"vless://u@h:443?security=reality#n1",
		"not-a-uri-but-http",
	}, nil)
	if len(errs) != 0 {
		t.Fatalf("proxy import errors: %v", errs)
	}
	if pCreated != 2 || pSkipped != 1 {
		t.Fatalf("proxies: created=%d skipped=%d", pCreated, pSkipped)
	}
	proxies, _ := st.ListProxies(ctx)
	if len(proxies) != 2 {
		t.Fatalf("want 2 proxies, got %d", len(proxies))
	}
	if proxies[0].URI == "" {
		t.Fatal("URI должен расшифровываться")
	}
}

func TestStatsSince(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "go")
	for i := 0; i < 5; i++ {
		_, _ = st.InsertLog(ctx, &RequestLog{
			PoolID: "go", HTTPStatus: 200, TTFBMs: intPtr(100 + i*10),
			PromptTokens: 10, CompletionTokens: 5,
		})
	}
	st2, err := st.StatsSince(ctx, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if st2.Requests24h != 5 {
		t.Fatalf("requests=%d", st2.Requests24h)
	}
	if st2.AvgTTFB <= 0 {
		t.Fatal("avg ttfb should be > 0")
	}
}

func TestPoolFreeOnlyPersistence(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "go")

	p := &Pool{
		ID: "zen", Name: "zen", UpstreamBaseURL: "https://example.com/v1", ProviderID: "p",
		Strategy: StrategyRoundRobin, StickyTTLsec: 1800, MaxConcurrentPerKey: 1,
		MaxWaitExhaustedSec: 15, HedgeDelayMs: 4000, FreeOnly: true, Enabled: true,
	}
	if err := st.CreatePool(ctx, p); err != nil {
		t.Fatalf("create zen: %v", err)
	}
	got, err := st.GetPool(ctx, "zen")
	if err != nil {
		t.Fatal(err)
	}
	if !got.FreeOnly {
		t.Fatal("free_only должен сохраниться при создании")
	}
	goPool, err := st.GetPool(ctx, "go")
	if err != nil {
		t.Fatal(err)
	}
	if goPool.FreeOnly {
		t.Fatal("обычный пул не должен получить free_only")
	}

	got.FreeOnly = false
	if err := st.UpdatePool(ctx, got); err != nil {
		t.Fatalf("update pool: %v", err)
	}
	got, _ = st.GetPool(ctx, "zen")
	if got.FreeOnly {
		t.Fatal("free_only=false должен сохраниться при обновлении")
	}
	got.FreeOnly = true
	if err := st.UpdatePool(ctx, got); err != nil {
		t.Fatalf("update pool back: %v", err)
	}
	got, _ = st.GetPool(ctx, "zen")
	if !got.FreeOnly {
		t.Fatal("free_only=true должен сохраниться при обновлении")
	}
}

// База, созданная до появления pools.free_only (v1.0.4), должна мигрировать
// при открытии: колонка добавляется, старые строки читаются с free_only=false.
func TestMigrationAddsFreeOnlyColumn(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "old.db")
	c, err := crypto.LoadOrCreateMasterKey(filepath.Join(dir, "master.key.dpapi"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", DSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE pools (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    upstream_base_url TEXT NOT NULL,
    provider_id TEXT NOT NULL,
    strategy TEXT NOT NULL DEFAULT 'burst_sticky',
    sticky_ttl_sec INTEGER NOT NULL DEFAULT 1800,
    max_concurrent_per_key INTEGER NOT NULL DEFAULT 1,
    max_wait_exhausted_sec INTEGER NOT NULL DEFAULT 15,
    rpm_soft_limit_default INTEGER NOT NULL DEFAULT 0,
    hedge_enabled INTEGER NOT NULL DEFAULT 0,
    hedge_delay_ms INTEGER NOT NULL DEFAULT 4000,
    prewarm_connections INTEGER NOT NULL DEFAULT 1,
    fallback_pool_id TEXT,
    is_default INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
)`)
	if err != nil {
		t.Fatalf("old schema: %v", err)
	}
	_, err = raw.Exec(`INSERT INTO pools (id, name, upstream_base_url, provider_id) VALUES ('zen', 'OpenCode Zen Free', 'https://opencode.ai/zen/v1', 'p')`)
	if err != nil {
		t.Fatalf("insert old row: %v", err)
	}
	_ = raw.Close()

	st, err := Open(dbPath, c)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	ctx := context.Background()
	got, err := st.GetPool(ctx, "zen")
	if err != nil {
		t.Fatalf("get zen: %v", err)
	}
	if got.FreeOnly {
		t.Fatal("старая строка должна читаться с free_only=false")
	}
	if got.UpstreamBaseURL != "https://opencode.ai/zen/v1" {
		t.Fatalf("upstream изменён миграцией: %s", got.UpstreamBaseURL)
	}
	var cnt int
	if err := st.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('pools') WHERE name='free_only'`).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("колонка free_only не добавлена: cnt=%d", cnt)
	}
	_ = st.Close()

	// Повторное открытие (ensureColumn при уже существующей колонке) идемпотентно.
	st2, err := Open(dbPath, c)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	_ = st2.Close()
}

func TestResetCooldownClearsLearnedRPM(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "go")
	acc, err := st.CreateAccount(ctx, AccountInput{PoolID: "go", Label: "a", APIKey: "sk-reset"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetAccountMetrics(ctx, acc.ID, 123, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.SetAccountState(ctx, acc.ID, StateCooldownRate, ptrTimeT(time.Now().Add(time.Hour)), 2, "429", intPtr(429)); err != nil {
		t.Fatal(err)
	}
	if err := st.ResetCooldown(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetAccount(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateActive || got.CooldownUntil != nil || got.BackoffStep != 0 {
		t.Fatalf("reset не сбросил состояние: state=%s cooldown=%v step=%d", got.State, got.CooldownUntil, got.BackoffStep)
	}
	if got.LearnedRPMLimit != 0 {
		t.Fatalf("reset должен сбрасывать learned_rpm_limit, получено %d", got.LearnedRPMLimit)
	}
	if got.LastError != nil || got.LastHTTPStatus != nil {
		t.Fatalf("reset должен очищать last_error/last_http_status: %v %v", got.LastError, got.LastHTTPStatus)
	}
	if got.EWMATTFBMs != 123 {
		t.Fatalf("EWMA не должен сбрасываться: %v", got.EWMATTFBMs)
	}
}

func TestMigrateZenPool(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()

	// Нет пула zen — миграция ничего не делает и не падает.
	if changed, err := st.MigrateZenPool(ctx); err != nil || changed {
		t.Fatalf("без zen: changed=%v err=%v", changed, err)
	}

	// Legacy-адрес (в т.ч. с хвостовым слэшем) → новый эндпоинт + free_only.
	legacy := &Pool{
		ID: "zen", Name: "OpenCode Zen Free", UpstreamBaseURL: "https://opencode.ai/zen/v1/",
		ProviderID: "p", Strategy: StrategyRoundRobin, StickyTTLsec: 1800,
		MaxConcurrentPerKey: 1, MaxWaitExhaustedSec: 15, HedgeDelayMs: 4000, Enabled: true,
	}
	if err := st.CreatePool(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	changed, err := st.MigrateZenPool(ctx)
	if err != nil || !changed {
		t.Fatalf("миграция legacy zen: changed=%v err=%v", changed, err)
	}
	got, err := st.GetPool(ctx, "zen")
	if err != nil {
		t.Fatal(err)
	}
	if got.UpstreamBaseURL != "https://opencode.ai/inference/go/openai/v1" {
		t.Fatalf("upstream после миграции: %s", got.UpstreamBaseURL)
	}
	if !got.FreeOnly {
		t.Fatal("после миграции zen должен быть free_only")
	}

	// Повторный запуск идемпотентен.
	if changed, err := st.MigrateZenPool(ctx); err != nil || changed {
		t.Fatalf("повторная миграция: changed=%v err=%v", changed, err)
	}

	// Пул уже на новом адресе: пользовательский free_only=false не перетирается.
	got.FreeOnly = false
	if err := st.UpdatePool(ctx, got); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.MigrateZenPool(ctx); err != nil || changed {
		t.Fatalf("кастомный zen не должен мигрировать: changed=%v err=%v", changed, err)
	}
	got, _ = st.GetPool(ctx, "zen")
	if got.FreeOnly {
		t.Fatal("MigrateZenPool не должен перетирать free_only у уже мигрированного пула")
	}
}

func strPtr(s string) *string { return &s }
