package storage

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestSourceCRUDAndValidation(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	seedPool(t, st, "router")

	if _, err := st.CreateSource(ctx, "router", SourceInput{Name: "x", BaseURL: "ftp://bad", ModelMap: map[string]string{"a": "b"}}); err == nil {
		t.Fatal("некорректный base_url должен отклоняться")
	}
	if _, err := st.CreateSource(ctx, "router", SourceInput{Name: "x", BaseURL: "https://a.example/v1"}); err == nil {
		t.Fatal("пустая карта моделей должна отклоняться")
	}
	if _, err := st.CreateSource(ctx, "nope", SourceInput{Name: "x", BaseURL: "https://a.example/v1", ModelMap: map[string]string{"a": "b"}}); err == nil {
		t.Fatal("несуществующий пул должен отклоняться")
	}
	if _, err := st.CreateSource(ctx, "router", SourceInput{Name: "x", BaseURL: "https://a.example/v1", ProxyID: strPtr("prx_missing"), ModelMap: map[string]string{"a": "b"}}); err == nil {
		t.Fatal("несуществующий прокси должен отклоняться")
	}

	src, err := st.CreateSource(ctx, "router", SourceInput{
		Name: "elys", BaseURL: "https://elys.example/v1/", APIKey: "sk-secret-123456",
		ModelMap: map[string]string{"deepseek": "deepseek/deepseek-v4.1-flash"},
	})
	if err != nil {
		t.Fatalf("create source: %v", err)
	}
	if src.BaseURL != "https://elys.example/v1" {
		t.Fatalf("base_url не нормализован: %q", src.BaseURL)
	}
	if src.APIKey != "sk-secret-123456" {
		t.Fatal("ключ должен расшифровываться")
	}
	if src.APIKeyMask == "" || src.APIKeyMask == src.APIKey || strings.Contains(src.APIKeyMask, "secret") {
		t.Fatalf("некорректная маска ключа: %q", src.APIKeyMask)
	}
	if src.Priority != 100 || !src.Enabled || src.State != StateActive || src.CooldownUntil != nil {
		t.Fatalf("неожиданные значения по умолчанию: %+v", src)
	}
	if src.ModelMap["deepseek"] != "deepseek/deepseek-v4.1-flash" {
		t.Fatalf("model_map потерян: %+v", src.ModelMap)
	}

	p2 := 10
	src2, err := st.CreateSource(ctx, "router", SourceInput{
		Name: "second", BaseURL: "https://second.example/v1", Priority: &p2,
		ModelMap: map[string]string{"glm": "z-ai/glm-5.3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSources(ctx, "router")
	if err != nil || len(list) != 2 {
		t.Fatalf("list sources: %v len=%d", err, len(list))
	}
	if list[0].ID != src2.ID {
		t.Fatalf("источники должны сортироваться по priority (первый %s)", list[0].Name)
	}

	// Прокси-привязка.
	prx, err := st.CreateProxy(ctx, ProxyInput{URI: "http://user:pass@10.0.0.1:8080"})
	if err != nil {
		t.Fatal(err)
	}
	upd, err := st.UpdateSource(ctx, src.ID, UpdateSourceInput{ProxyID: &prx.ID})
	if err != nil {
		t.Fatalf("update proxy_id: %v", err)
	}
	if upd.ProxyID == nil || *upd.ProxyID != prx.ID {
		t.Fatalf("proxy_id не сохранён: %+v", upd.ProxyID)
	}
	// Очистка прокси пустой строкой.
	empty := ""
	upd, err = st.UpdateSource(ctx, src.ID, UpdateSourceInput{ProxyID: &empty})
	if err != nil || upd.ProxyID != nil {
		t.Fatalf("proxy_id не очищен: %v %v", err, upd.ProxyID)
	}

	// Частичное обновление: карта моделей, приоритет, enabled, ключ.
	nm := map[string]string{"deepseek": "deepseek-v4.1-flash", "glm": "glm-5.3"}
	pr := 5
	en := false
	nk := "sk-new-key-999999"
	up2, err := st.UpdateSource(ctx, src2.ID, UpdateSourceInput{ModelMap: &nm, Priority: &pr, Enabled: &en, APIKey: &nk})
	if err != nil {
		t.Fatalf("update source: %v", err)
	}
	if up2.Priority != 5 || up2.Enabled || len(up2.ModelMap) != 2 || up2.APIKey != nk {
		t.Fatalf("обновление не применилось: %+v", up2)
	}
	// Без передачи APIKey ключ сохраняется.
	pr3 := 7
	up3, err := st.UpdateSource(ctx, src2.ID, UpdateSourceInput{Priority: &pr3})
	if err != nil {
		t.Fatal(err)
	}
	if up3.APIKey != nk {
		t.Fatalf("ключ потерян при частичном обновлении: %q", up3.APIKey)
	}

	// Счётчики и состояния.
	until := time.Now().Add(time.Minute)
	if err := st.RecordSourceFailure(ctx, src.ID, StateCooldownRate, &until, "rate_limit HTTP 429", 429); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetSource(ctx, src.ID)
	if got.State != StateCooldownRate || got.CooldownUntil == nil || got.TotalRequests != 1 || got.FailedRequests != 1 {
		t.Fatalf("после failure: %+v", got)
	}
	if got.LastError == nil || !strings.Contains(*got.LastError, "rate_limit") || got.LastHTTPStatus == nil || *got.LastHTTPStatus != 429 {
		t.Fatalf("last_error/last_http_status не записаны: %v %v", got.LastError, got.LastHTTPStatus)
	}
	if err := st.RecordSourceSuccess(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetSource(ctx, src.ID)
	if got.State != StateActive || got.CooldownUntil != nil || got.LastError != nil || got.SuccessRequests != 1 || got.TotalRequests != 2 {
		t.Fatalf("после success: %+v", got)
	}
	_ = st.RecordSourceFailure(ctx, src.ID, StateCooldownQuota, &until, "quota", 402)
	if err := st.ResetSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetSource(ctx, src.ID)
	if got.State != StateActive || got.CooldownUntil != nil || got.LastError != nil {
		t.Fatalf("reset не сбросил состояние: %+v", got)
	}

	if err := st.DeleteSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSource(ctx, src.ID); err != ErrNotFound {
		t.Fatalf("ожидался ErrNotFound, получено %v", err)
	}
	if err := st.DeleteSource(ctx, src.ID); err != ErrNotFound {
		t.Fatalf("повторное удаление: %v", err)
	}
}
