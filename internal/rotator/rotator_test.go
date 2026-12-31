package rotator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/storage"
)

type testEnv struct {
	st *storage.Store
	e  *Engine
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreateMasterKey(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := storage.Open(filepath.Join(dir, "db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e, err := NewEngine(context.Background(), st, events.NewHub(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return &testEnv{st: st, e: e}
}

func (env *testEnv) pool(t *testing.T, id, strategy string, rpmDefault, maxWait int, fallback *string) {
	t.Helper()
	p := &storage.Pool{
		ID: id, Name: id, UpstreamBaseURL: "https://example.com/v1", ProviderID: "prov-" + id,
		Strategy: strategy, StickyTTLsec: 1800, MaxConcurrentPerKey: 1,
		MaxWaitExhaustedSec: maxWait, RPMSoftLimitDefault: rpmDefault,
		HedgeDelayMs: 4000, PrewarmConnections: false, FallbackPoolID: fallback,
		IsDefault: id == "go", Enabled: true,
	}
	if err := env.st.CreatePool(context.Background(), p); err != nil {
		t.Fatalf("pool %s: %v", id, err)
	}
}

func (env *testEnv) account(t *testing.T, pool, key string, weight int) *storage.Account {
	t.Helper()
	a, err := env.st.CreateAccount(context.Background(), storage.AccountInput{
		PoolID: pool, Label: key, APIKey: key, Weight: weight,
	})
	if err != nil {
		t.Fatalf("account %s: %v", key, err)
	}
	return a
}

func (env *testEnv) selectOrFail(t *testing.T, pool, session string) *Selection {
	t.Helper()
	sel, err := env.e.Select(context.Background(), SelectRequest{PoolID: pool, SessionKey: session})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	return sel
}

// При имитации лимита 3 RPM на ключ пул из 5 ключей держит 15 RPM
// с упреждающим окном и без холостых 429.
func TestRPMWindow15Across5Keys(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyBurstSticky, 3, 1, nil)
	var ids []string
	for i := 0; i < 5; i++ {
		a := env.account(t, "go", fmt.Sprintf("sk-%d", i), 1)
		ids = append(ids, a.ID)
	}

	counts := map[string]int{}
	for i := 0; i < 15; i++ {
		sel := env.selectOrFail(t, "go", fmt.Sprintf("ses-conv-%d", i))
		counts[sel.Account.ID]++
		env.e.Release(sel.Account.ID)
	}
	total := 0
	for _, id := range ids {
		if counts[id] > 3 {
			t.Fatalf("ключ %s получил %d запросов > лимита 3", id, counts[id])
		}
		total += counts[id]
	}
	if total != 15 {
		t.Fatalf("всего выбрано %d, ожидалось 15", total)
	}
	if env.e.Metrics().Saved429.Load() == 0 {
		t.Fatal("упреждающие паузы должны быть зафиксированы")
	}

	// 16-й запрос в том же окне: ёмкость исчерпана -> ErrExhausted после ожидания.
	start := time.Now()
	_, err := env.e.Select(context.Background(), SelectRequest{PoolID: "go", SessionKey: "ses-overflow"})
	if err == nil {
		t.Fatal("ожидалась ошибка истощения")
	}
	if time.Since(start) < 900*time.Millisecond {
		t.Fatal("должно было быть ожидание max_wait_exhausted")
	}
}

// Сессия стабильна на одном ключе и изолирована между ключами.
func TestSessionIsolationAndStability(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyBurstSticky, 0, 1, nil)
	a1 := env.account(t, "go", "sk-a", 1)
	a2 := env.account(t, "go", "sk-b", 1)

	// Валидный на текущий момент 12-hex timestamp-префикс (иначе DeriveSessionID
	// подставит now, и два вызова в разные миллисекунды дадут разные ID).
	raw := fmt.Sprintf("ses_%012x%s", time.Now().UnixMilli(), strings.Repeat("0", 32))
	_ = a2

	sel1 := env.selectOrFail(t, "go", raw)
	env.e.Release(sel1.Account.ID)
	sel2 := env.selectOrFail(t, "go", raw)
	env.e.Release(sel2.Account.ID)
	if sel1.Account.ID != sel2.Account.ID {
		t.Fatal("burst_sticky должен держать сессию на одном ключе")
	}
	if sel1.SessionID != sel2.SessionID {
		t.Fatal("SessionID стабилен внутри аккаунта")
	}
	if _, ok := crypto.ParseSessionTimestamp(sel1.SessionID, time.Now()); !ok {
		t.Fatalf("невалидный session id: %s", sel1.SessionID)
	}

	// Удерживаем первый ключ (in-flight) — параллельный запрос той же сессии
	// spillover на другой ключ.
	hold := env.selectOrFail(t, "go", raw) // без Release
	other, err := env.e.Select(context.Background(), SelectRequest{PoolID: "go", SessionKey: raw})
	if err != nil {
		t.Fatal(err)
	}
	if other.Account.ID == hold.Account.ID {
		t.Fatal("при занятом ключе должен быть spillover на другой")
	}
	if other.SessionID == hold.SessionID {
		t.Fatal("сессии разных аккаунтов должны отличаться")
	}
	if _, ok := crypto.ParseSessionTimestamp(other.SessionID, time.Now()); !ok {
		t.Fatalf("невалидный session id spillover: %s", other.SessionID)
	}
	env.e.Release(hold.Account.ID)
	env.e.Release(other.Account.ID)
	_ = a1
}

func TestStateMachineTransitions(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 1, nil)
	a := env.account(t, "go", "sk-state", 1)
	ctx := context.Background()

	// 429 -> cooldown rate limit.
	kind := env.e.ReportFailure(ctx, a.ID, FailureInfo{Status: 429, Headers: map[string][]string{
		"Retry-After": {"12"},
	}})
	if kind != KindRateLimit {
		t.Fatalf("kind=%s", kind)
	}
	got, _ := env.st.GetAccount(ctx, a.ID)
	if got.State != storage.StateCooldownRate || got.CooldownUntil == nil {
		t.Fatalf("429 transition wrong: %s", got.State)
	}
	if d := time.Until(*got.CooldownUntil); d < 10*time.Second || d > 14*time.Second {
		t.Fatalf("retry-after 12s не учтён: %v", d)
	}

	// 402 -> quota.
	a2 := env.account(t, "go", "sk-quota", 1)
	env.e.ReportFailure(ctx, a2.ID, FailureInfo{Status: 402, Body: []byte(`{"error":{"message":"insufficient_quota"}}`)})
	got2, _ := env.st.GetAccount(ctx, a2.ID)
	if got2.State != storage.StateCooldownQuota {
		t.Fatalf("402 -> %s", got2.State)
	}

	// 403 FreeTierError -> НЕ invalid.
	a3 := env.account(t, "go", "sk-free", 1)
	env.e.ReportFailure(ctx, a3.ID, FailureInfo{Status: 403, Body: []byte(`{"error":{"type":"FreeTierError"}}`)})
	got3, _ := env.st.GetAccount(ctx, a3.ID)
	if got3.State != storage.StateCooldownFreeTier {
		t.Fatalf("403 FreeTier -> %s", got3.State)
	}

	// 401 -> INVALID.
	a4 := env.account(t, "go", "sk-invalid", 1)
	env.e.ReportFailure(ctx, a4.ID, FailureInfo{Status: 401, Body: []byte(`invalid_api_key`)})
	got4, _ := env.st.GetAccount(ctx, a4.ID)
	if got4.State != storage.StateInvalid {
		t.Fatalf("401 -> %s", got4.State)
	}

	// 3 последовательных 5xx -> breaker 5 минут.
	a5 := env.account(t, "go", "sk-5xx", 1)
	for i := 0; i < 3; i++ {
		env.e.ReportFailure(ctx, a5.ID, FailureInfo{Status: 503})
	}
	got5, _ := env.st.GetAccount(ctx, a5.ID)
	if got5.State != storage.StateCooldownTransient || got5.CooldownUntil == nil {
		t.Fatalf("breaker state: %s", got5.State)
	}
	if d := time.Until(*got5.CooldownUntil); d < 4*time.Minute {
		t.Fatalf("breaker cooldown должен быть ~5m, получено %v", d)
	}
}

func TestAutolearnRPMAndEWMA(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 5, nil)
	a := env.account(t, "go", "sk-learn", 1)
	ctx := context.Background()

	// K=6 запросов в текущем окне (как в реальном трафике — через Select).
	for i := 0; i < 6; i++ {
		sel := env.selectOrFail(t, "go", fmt.Sprintf("learn-%d", i))
		env.e.Release(sel.Account.ID)
	}

	// После K запросов пришёл 429 — автообучение: learned = K-1 = 5.
	env.e.ReportFailure(ctx, a.ID, FailureInfo{Status: 429})
	env.e.flushDirtyMetrics(ctx)
	got, _ := env.st.GetAccount(ctx, a.ID)
	if got.LearnedRPMLimit != 5 {
		t.Fatalf("learned rpm = %d, ожидалось 5 (K-1)", got.LearnedRPMLimit)
	}

	// EWMA alpha=0.3.
	env.e.ReportSuccess(ctx, a.ID, 100, 0, 0)
	env.e.ReportSuccess(ctx, a.ID, 200, 0, 0)
	env.e.flushDirtyMetrics(ctx)
	got, _ = env.st.GetAccount(ctx, a.ID)
	want := 0.3*200 + 0.7*100
	if abs(got.EWMATTFBMs-want) > 0.5 {
		t.Fatalf("ewma = %v, want %v", got.EWMATTFBMs, want)
	}
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func TestCrossPoolFallback(t *testing.T) {
	env := newEnv(t)
	fb := "zen"
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 1, &fb)
	env.pool(t, "zen", storage.StrategyRoundRobin, 0, 1, nil)
	bad := env.account(t, "go", "sk-bad", 1)
	env.account(t, "zen", "sk-zen", 1)
	ctx := context.Background()
	if err := env.st.SetAccountState(ctx, bad.ID, storage.StateInvalid, nil, 0, "x", nil); err != nil {
		t.Fatal(err)
	}
	env.e.Invalidate("go")

	sel, err := env.e.Select(ctx, SelectRequest{PoolID: "go", SessionKey: "s"})
	if err != nil {
		t.Fatalf("fallback select: %v", err)
	}
	if sel.Pool.ID != "zen" {
		t.Fatalf("ожидался пул zen, получен %s", sel.Pool.ID)
	}
}

func TestRoundRobinAndLeastUsed(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "rr", storage.StrategyRoundRobin, 0, 5, nil)
	var rrIDs []string
	for i := 0; i < 3; i++ {
		rrIDs = append(rrIDs, env.account(t, "rr", fmt.Sprintf("rr-%d", i), 1).ID)
	}
	counts := map[string]int{}
	for i := 0; i < 6; i++ {
		sel := env.selectOrFail(t, "rr", fmt.Sprintf("s-%d", i))
		counts[sel.Account.ID]++
		env.e.Release(sel.Account.ID)
	}
	for _, id := range rrIDs {
		if counts[id] != 2 {
			t.Fatalf("RR: ключ %s получил %d (ожидалось 2)", id, counts[id])
		}
	}

	// least_used: у первого ключа накручиваем историю.
	env.pool(t, "lu", storage.StrategyLeastUsed, 0, 5, nil)
	lu1 := env.account(t, "lu", "lu-1", 1)
	lu2 := env.account(t, "lu", "lu-2", 1)
	env.e.mu.Lock()
	w := &slidingWindow{}
	for i := 0; i < 10; i++ {
		w.add(time.Now())
	}
	env.e.windows[lu1.ID] = w
	env.e.mu.Unlock()
	sel := env.selectOrFail(t, "lu", "lu-session")
	if sel.Account.ID != lu2.ID {
		t.Fatalf("least_used должен выбрать незагруженный ключ, выбран %s vs %s", sel.Account.ID, lu1.ID)
	}
}

func TestWeightedCycleDistribution(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "w", storage.StrategyWeightedCycle, 0, 5, nil)
	w1 := env.account(t, "w", "w-1", 1)
	w2 := env.account(t, "w", "w-2", 2)
	w3 := env.account(t, "w", "w-3", 3)
	counts := map[string]int{}
	for i := 0; i < 60; i++ {
		sel := env.selectOrFail(t, "w", fmt.Sprintf("w-s-%d", i))
		counts[sel.Account.ID]++
		env.e.Release(sel.Account.ID)
	}
	if counts[w3.ID] <= counts[w2.ID] || counts[w2.ID] <= counts[w1.ID] {
		t.Fatalf("веса не отражены: %+v", counts)
	}
	if counts[w1.ID] < 5 || counts[w1.ID] > 15 {
		t.Fatalf("w1=%d вне ожидаемого ~10", counts[w1.ID])
	}
	if counts[w3.ID] < 25 || counts[w3.ID] > 35 {
		t.Fatalf("w3=%d вне ожидаемого ~30", counts[w3.ID])
	}
}

func TestCooldownExpiryAllowsTrial(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 1, nil)
	a := env.account(t, "go", "sk-cd", 1)
	ctx := context.Background()
	past := time.Now().Add(-time.Minute)
	if err := env.st.SetAccountState(ctx, a.ID, storage.StateCooldownTransient, &past, 1, "", nil); err != nil {
		t.Fatal(err)
	}
	env.e.Invalidate("go")
	sel, err := env.e.Select(ctx, SelectRequest{PoolID: "go", SessionKey: "s"})
	if err != nil {
		t.Fatalf("истёкший cooldown должен допускать trial: %v", err)
	}
	if sel.Account.ID != a.ID {
		t.Fatal("должен быть выбран единственный ключ")
	}
}

// 429 оконной квоты (FreeUsageLimitError с длинным Retry-After) — не RPM-сигнал:
// автообучение learned_rpm_limit не должно срабатывать, иначе ключ получает
// искусственную паузу RPM после каждого запроса.
func TestQuotaStyle429DoesNotLearnRPM(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 5, nil)
	a := env.account(t, "go", "sk-quota-429", 1)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		sel := env.selectOrFail(t, "go", fmt.Sprintf("q-%d", i))
		env.e.Release(sel.Account.ID)
	}
	h := http.Header{"Retry-After": {"3600"}}
	body := []byte(`{"type":"error","error":{"type":"FreeUsageLimitError","message":"Free usage limit reached"}}`)
	kind := env.e.ReportFailure(ctx, a.ID, FailureInfo{Status: 429, Headers: h, Body: body})
	if kind != KindRateLimit {
		t.Fatalf("kind=%s, ожидался rate_limit", kind)
	}
	env.e.flushDirtyMetrics(ctx)
	got, _ := env.st.GetAccount(ctx, a.ID)
	if got.LearnedRPMLimit != 0 {
		t.Fatalf("learned rpm = %d, оконная квота не должна обучать RPM", got.LearnedRPMLimit)
	}
	if got.State != storage.StateCooldownRate || got.CooldownUntil == nil {
		t.Fatalf("состояние %s, ожидался cooldown rate limit по Retry-After", got.State)
	}
	if d := time.Until(*got.CooldownUntil); d < 55*time.Minute || d > 65*time.Minute {
		t.Fatalf("Retry-After 3600s не учтён: %v", d)
	}

	// Контроль: короткий Retry-After (обычный RPM-лимит) по-прежнему обучает.
	b := env.account(t, "go", "sk-rpm-429", 1)
	env.e.Invalidate("go")
	for i := 0; i < 4; i++ {
		sel := env.selectOrFail(t, "go", fmt.Sprintf("r-%d", i))
		env.e.Release(sel.Account.ID)
	}
	env.e.ReportFailure(ctx, b.ID, FailureInfo{Status: 429, Headers: http.Header{"Retry-After": {"5"}}})
	env.e.flushDirtyMetrics(ctx)
	gotB, _ := env.st.GetAccount(ctx, b.ID)
	if gotB.LearnedRPMLimit != 3 {
		t.Fatalf("learned rpm = %d, ожидалось 3 (K-1)", gotB.LearnedRPMLimit)
	}
}

// GoUsageLimitError в теле 429 без Retry-After — тоже оконная квота, не RPM-сигнал.
func TestUsageLimit429BodyWithoutHeaderDoesNotLearnRPM(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 5, nil)
	a := env.account(t, "go", "sk-go-limit", 1)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		sel := env.selectOrFail(t, "go", fmt.Sprintf("gl-%d", i))
		env.e.Release(sel.Account.ID)
	}
	body := []byte(`{"type":"error","error":{"type":"GoUsageLimitError","message":"OpenCode Go usage limit reached (monthly)"}}`)
	if kind := env.e.ReportFailure(ctx, a.ID, FailureInfo{Status: 429, Body: body}); kind != KindRateLimit {
		t.Fatalf("kind=%s, ожидался rate_limit", kind)
	}
	env.e.flushDirtyMetrics(ctx)
	got, _ := env.st.GetAccount(ctx, a.ID)
	if got.LearnedRPMLimit != 0 {
		t.Fatalf("learned rpm = %d, оконная квота без Retry-After не должна обучать RPM", got.LearnedRPMLimit)
	}
}

// 402 FREE_LIMIT (Pollinations и подобные) — короткий лимит частоты, не квота.
func TestFreeLimit402ClassifiedAsRateLimit(t *testing.T) {
	body := []byte(`{"status":402,"success":false,"error":{"code":"FREE_LIMIT","message":"Free limit reached: 1 reply every 45 seconds per network. Retry after 18s, or get unlimited replies with a Pollinations API key"}}`)
	if kind := ClassifyFailure(FailureInfo{Status: 402, Body: body}); kind != KindRateLimit {
		t.Fatalf("kind=%s, ожидался rate_limit", kind)
	}
	// Обычная 402-квота остаётся квотой.
	if kind := ClassifyFailure(FailureInfo{Status: 402, Body: []byte(`{"error":{"message":"insufficient_quota"}}`)}); kind != KindQuota {
		t.Fatalf("обычный 402 классифицирован как %s", kind)
	}
}

// 429 «inference service is overloaded» — перегрузка сервиса, а не лимит ключа:
// KindTransient (короткая пауза), RPM не обучается.
func TestOverloaded429ClassifiedAsTransient(t *testing.T) {
	body := []byte(`{"error":{"type":"server_error","message":"The inference service is overloaded. Please try again later."}}`)
	h := http.Header{"Retry-After": {"5"}}
	if kind := ClassifyFailure(FailureInfo{Status: 429, Headers: h, Body: body}); kind != KindTransient {
		t.Fatalf("kind=%s, ожидался transient", kind)
	}
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 5, nil)
	a := env.account(t, "go", "sk-overload", 1)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		sel := env.selectOrFail(t, "go", fmt.Sprintf("ov-%d", i))
		env.e.Release(sel.Account.ID)
	}
	if kind := env.e.ReportFailure(ctx, a.ID, FailureInfo{Status: 429, Headers: h, Body: body}); kind != KindTransient {
		t.Fatalf("ReportFailure kind=%s", kind)
	}
	env.e.flushDirtyMetrics(ctx)
	got, _ := env.st.GetAccount(ctx, a.ID)
	if got.LearnedRPMLimit != 0 {
		t.Fatalf("learned rpm = %d, перегрузка сервера не должна обучать RPM", got.LearnedRPMLimit)
	}
	if got.State != storage.StateCooldownTransient {
		t.Fatalf("state=%s, ожидался COOLDOWN_TRANSIENT", got.State)
	}
}

// 400 «trains on request data» — политика организации, а не ошибка клиента:
// классифицируется как ключевой блок (failover на другой ключ), а не KindClient.
func TestPrivacyPolicy400ClassifiedAsKeyBlock(t *testing.T) {
	body := []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Every provider serving this model trains on request data. Turn on \"Allow paid endpoints that train on request data\" at https://opencode.ai/console/org_x/settings/privacy#training to use it."}}`)
	kind := ClassifyBadRequest(FailureInfo{Status: 400, Body: body})
	if kind != KindFreeTierBlock {
		t.Fatalf("kind=%s, ожидался free_tier_block", kind)
	}
	// Произвольный текст 400 (даже со словами-маркерами вроде unauthorized/quota)
	// обязан оставаться клиентской ошибкой — иначе один запрос переводит все ключи
	// в INVALID/cooldown.
	dangerous := [][]byte{
		[]byte(`{"error":{"type":"invalid_request_error","message":"model unauthorized-free not found"}}`),
		[]byte(`{"error":{"message":"invalid token in field: usage limit reached"}}`),
		[]byte(`{"error":{"message":"insufficient_quota unauthorized rate_limit_error"}}`),
		[]byte(`bad json`),
	}
	for _, b := range dangerous {
		if got := ClassifyBadRequest(FailureInfo{Status: 400, Body: b}); got != KindClient {
			t.Fatalf("400 %q классифицирован как %s, ожидался client", string(b), got)
		}
	}
	// Не-400 статус через ClassifyBadRequest не классифицируется как ключевой отказ.
	if got := ClassifyBadRequest(FailureInfo{Status: 403, Body: body}); got != KindClient {
		t.Fatalf("403 через ClassifyBadRequest: %s", got)
	}

	env := newEnv(t)
	env.pool(t, "zen", storage.StrategyRoundRobin, 0, 1, nil)
	a := env.account(t, "zen", "sk-policy", 1)
	ctx := context.Background()
	env.e.ReportFailure(ctx, a.ID, FailureInfo{Status: 400, Body: body})
	got, _ := env.st.GetAccount(ctx, a.ID)
	if got.State != storage.StateCooldownFreeTier || got.CooldownUntil == nil {
		t.Fatalf("состояние %s, ожидался COOLDOWN_FREE_TIER_BLOCK", got.State)
	}
}

// Отключённый пул (enabled=false) не обслуживает запросы даже по явному ID.
func TestDisabledPoolNotServiced(t *testing.T) {
	env := newEnv(t)
	env.pool(t, "go", storage.StrategyRoundRobin, 0, 1, nil)
	env.account(t, "go", "sk-dis", 1)
	ctx := context.Background()
	p, err := env.st.GetPool(ctx, "go")
	if err != nil {
		t.Fatal(err)
	}
	p.Enabled = false
	if err := env.st.UpdatePool(ctx, p); err != nil {
		t.Fatal(err)
	}
	env.e.Invalidate("go")
	if _, err := env.e.Select(ctx, SelectRequest{PoolID: "go", SessionKey: "s"}); !errors.Is(err, ErrPoolDisabled) {
		t.Fatalf("err=%v, ожидался ErrPoolDisabled", err)
	}
}
