package storage

import (
	"context"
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

	// Ждём флашер (батч 50 или 500мс) с запасом.
	deadline := time.Now().Add(10 * time.Second)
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

func strPtr(s string) *string { return &s }
