package opencode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
)

func newModelsServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" || r.Header.Get("x-api-key") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","name":"Model 1"},{"id":"m2"}]}`))
	}))
}

const jsoncWithBuiltins = `{
  // Пользовательский комментарий сверху
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "opencode": {
      "name": "OpenCode Builtin",
      "options": { "apiKey": "sk-paid-main" }
    },
    "opencode-go": {
      "name": "OpenCode Go Builtin",
      "options": { "apiKey": "sk-paid-go" }
    }
  },
  "providers": {
    "opencode": { "canonical": "opencode" }
  },
  "theme": "dark"
}
`

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestApplyV2PreservesCommentsAndBuiltins(t *testing.T) {
	p := writeTemp(t, "opencode.jsonc", jsoncWithBuiltins)

	res, err := ApplyPatch(p, PatchOptions{
		BaseURL:   "http://127.0.0.1:18080/pool/go/v1",
		APIKey:    "local-token-123",
		Canonical: "opencode-go",
	})
	if err != nil {
		t.Fatalf("ApplyPatch: %v", err)
	}
	if !res.Changed {
		t.Fatal("ожидалось изменение")
	}

	raw, _ := os.ReadFile(p)
	out := string(raw)

	// Комментарий сохранён.
	if !strings.Contains(out, "Пользовательский комментарий сверху") {
		t.Fatal("комментарий JSONC потерян")
	}
	// Пользовательская секция сохранена.
	if !strings.Contains(out, `"theme": "dark"`) {
		t.Fatal("пользовательская секция theme потеряна")
	}

	clean := jsonc.ToJSON(raw)
	// Встроенные провайдеры не тронуты (оба представления).
	if gjson.GetBytes(clean, "provider.opencode.options.apiKey").String() != "sk-paid-main" {
		t.Fatal("встроенный provider.opencode изменён!")
	}
	if gjson.GetBytes(clean, "provider.opencode-go.options.apiKey").String() != "sk-paid-go" {
		t.Fatal("встроенный provider.opencode-go изменён!")
	}
	if gjson.GetBytes(clean, "providers.opencode.canonical").String() != "opencode" {
		t.Fatal("встроенный providers.opencode изменён!")
	}
	// Наш провайдер прописан в V2.
	if got := gjson.GetBytes(clean, "providers.opencode-free-pool.canonical").String(); got != "opencode-go" {
		t.Fatalf("canonical=%q", got)
	}
	if got := gjson.GetBytes(clean, "providers.opencode-free-pool.settings.baseURL").String(); got != "http://127.0.0.1:18080/pool/go/v1" {
		t.Fatalf("baseURL=%q", got)
	}
	if got := gjson.GetBytes(clean, "providers.opencode-free-pool.settings.apiKey").String(); got != "local-token-123" {
		t.Fatalf("apiKey=%q", got)
	}
	// Модели V2 не перезаписаны (их и не было — поле не должно появиться пустым).
	if gjson.GetBytes(clean, "providers.opencode-free-pool.models").Exists() {
		t.Fatal("models не должны создаваться в V2 без SyncModels")
	}

	// Повторное применение идемпотентно и комментарии целы.
	res2, err := ApplyPatch(p, PatchOptions{BaseURL: "http://127.0.0.1:18080/pool/go/v1", APIKey: "local-token-123", Canonical: "opencode-go"})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Changed {
		t.Fatal("повторный патч не должен менять файл")
	}
	raw2, _ := os.ReadFile(p)
	if !strings.Contains(string(raw2), "Пользовательский комментарий сверху") {
		t.Fatal("комментарий потерян после повторного патча")
	}
}

func TestApplyV1Shape(t *testing.T) {
	v1 := `{
  "provider": {
    "opencode-go": { "name": "Builtin" }
  }
}`
	p := writeTemp(t, "opencode.json", v1)
	res, err := ApplyPatch(p, PatchOptions{
		BaseURL:    "http://127.0.0.1:18080/v1",
		APIKey:     "tok",
		Models:     []ModelInfo{{ID: "gpt-4o", Name: "GPT-4o"}, {ID: "claude"}},
		SyncModels: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Version != 1 {
		t.Fatalf("version=%d, ожидалась V1", res.Version)
	}
	clean := jsonc.ToJSON(mustRead(t, p))
	base := "provider.opencode-free-pool"
	if gjson.GetBytes(clean, base+".npm").String() != "@ai-sdk/openai-compatible" {
		t.Fatal("npm поле V1 неверно")
	}
	if gjson.GetBytes(clean, base+".options.baseURL").String() != "http://127.0.0.1:18080/v1" {
		t.Fatal("baseURL V1 неверен")
	}
	if gjson.GetBytes(clean, base+".models.gpt-4o.name").String() != "GPT-4o" {
		t.Fatal("models V1 не записаны")
	}
	if !gjson.GetBytes(clean, base+".models.gpt-4o.tool_call").Bool() {
		t.Fatal("tool_call: true не выставлен — OpenCode не отдаст локальные инструменты")
	}
	if gjson.GetBytes(clean, "provider.opencode-go.name").String() != "Builtin" {
		t.Fatal("встроенный провайдер повреждён")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBackupRotationAndRestore(t *testing.T) {
	p := writeTemp(t, "opencode.jsonc", `{"providers":{}}`)
	for i := 0; i < 8; i++ {
		_, err := ApplyPatch(p, PatchOptions{
			BaseURL: "http://127.0.0.1:18080/pool/go/v1", APIKey: "k",
			Canonical: "opencode-go",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	backups := ListBackups(p)
	if len(backups) > maxBackups {
		t.Fatalf("бэкапов %d > %d", len(backups), maxBackups)
	}
	if len(backups) == 0 {
		t.Fatal("бэкапы не созданы")
	}
	// Восстановление самого старого из оставшихся.
	target := backups[len(backups)-1].Path
	if err := RestoreBackup(p, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("файл после restore отсутствует")
	}
}

func TestRemoveProviderOnly(t *testing.T) {
	p := writeTemp(t, "opencode.jsonc", jsoncWithBuiltins)
	if _, err := ApplyPatch(p, PatchOptions{BaseURL: "http://x/v1", APIKey: "k"}); err != nil {
		t.Fatal(err)
	}
	res, err := RemoveProvider(p, ProviderID)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed {
		t.Fatal("ожидалось изменение при удалении")
	}
	clean := jsonc.ToJSON(mustRead(t, p))
	if gjson.GetBytes(clean, "providers.opencode-free-pool").Exists() {
		t.Fatal("провайдер не удалён")
	}
	if gjson.GetBytes(clean, "provider.opencode-go").Exists() != true {
		t.Fatal("встроенный opencode-go затронут удалением")
	}
	if !strings.Contains(string(mustRead(t, p)), "Пользовательский комментарий") {
		t.Fatal("комментарий потерян при удалении")
	}
}

func TestDetectWithEnvAndPriority(t *testing.T) {
	root := t.TempDir()
	cfgDir := filepath.Join(root, "cfg")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// json и jsonc в одном каталоге: jsonc имеет приоритет в списке.
	if err := os.WriteFile(filepath.Join(cfgDir, "opencode.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "opencode.jsonc"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCODE_CONFIG_DIR", cfgDir)
	t.Setenv("APPDATA", filepath.Join(root, "appdata"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "local"))
	t.Setenv("USERPROFILE", root)

	res, err := Detect(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.ConfigDirEnvSet || res.ConfigDirEnv != cfgDir {
		t.Fatal("OPENCODE_CONFIG_DIR не обнаружен")
	}
	if len(res.Files) < 2 {
		t.Fatalf("ожидались файлы jsonc/json, получено %d", len(res.Files))
	}
	if !res.Files[0].Exists || res.Files[0].Format != FormatJSONC {
		t.Fatalf("первый кандидат должен быть существующим jsonc: %+v", res.Files[0])
	}
	if res.RecommendedPath != filepath.Join(cfgDir, "opencode.jsonc") {
		t.Fatalf("recommended=%s", res.RecommendedPath)
	}
}

func TestCompareModelsDrift(t *testing.T) {
	d := CompareModels([]string{"a", "b"}, []string{"b", "c"})
	if !d.Drifted || len(d.Added) != 1 || d.Added[0] != "c" || len(d.Removed) != 1 || d.Removed[0] != "a" {
		t.Fatalf("bad drift: %+v", d)
	}
	d2 := CompareModels([]string{"a"}, []string{"a"})
	if d2.Drifted {
		t.Fatal("ложный дрейф")
	}
}

func TestUnifiedDiffContainsMarkers(t *testing.T) {
	d := UnifiedDiff("{\n  \"a\": 1\n}\n", "{\n  \"a\": 2\n}\n", "x.json")
	if !strings.Contains(d, "-  \"a\": 1") || !strings.Contains(d, "+  \"a\": 2") {
		t.Fatalf("diff не содержит изменений:\n%s", d)
	}
	if !strings.Contains(d, "@@") {
		t.Fatal("diff без хуков @@")
	}
}

func TestPreviewDoesNotWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "missing.jsonc")
	res, err := PreviewPatch(p, PatchOptions{BaseURL: "http://x", APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("Preview не должен создавать файл")
	}
	if !strings.Contains(res.Patched, "opencode-free-pool") {
		t.Fatal("preview должен содержать патч")
	}
}

func TestFetchModelsParsing(t *testing.T) {
	// Проверяем парсинг через локальный HTTP-сервер.
	srv := newModelsServer(t)
	defer srv.Close()
	models, err := FetchUpstreamModels(context.Background(), srv.URL+"/v1", "key", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "m1" {
		t.Fatalf("models=%+v", models)
	}
}

func TestBOMAndNonDestructiveGuard(t *testing.T) {
	// UTF-8 BOM + ведущий комментарий + V1-схема с двумя встроенными провайдерами.
	content := "\uFEFF{\n  // ведущий комментарий\n  \"provider\": {\n" +
		"    \"opencode\": {\"name\": \"Paid Main\", \"options\": {\"apiKey\": \"sk-paid-main\"}},\n" +
		"    \"opencode-go\": {\"name\": \"Paid Go\", \"options\": {\"apiKey\": \"sk-paid-go\"}}\n" +
		"  },\n  \"theme\": \"dark\"\n}\n"
	p := writeTemp(t, "opencode.jsonc", content)

	res, err := ApplyPatch(p, PatchOptions{BaseURL: "http://127.0.0.1:18080/pool/go/v1", APIKey: "tok", SyncModels: false})
	if err != nil {
		t.Fatalf("ApplyPatch with BOM: %v", err)
	}
	if res.Version != 1 {
		t.Fatalf("BOM-файл V1 определён как V%d", res.Version)
	}
	out := string(mustRead(t, p))
	if !strings.Contains(out, "ведущий комментарий") {
		t.Fatalf("комментарий потерян:\n%s", out)
	}
	clean := jsonc.ToJSON([]byte(out))
	if gjson.GetBytes(clean, "provider.opencode.options.apiKey").String() != "sk-paid-main" {
		t.Fatal("встроенный provider.opencode повреждён")
	}
	if gjson.GetBytes(clean, "provider.opencode-go.options.apiKey").String() != "sk-paid-go" {
		t.Fatal("встроенный provider.opencode-go повреждён")
	}
	if gjson.GetBytes(clean, "theme").String() != "dark" {
		t.Fatal("пользовательская секция theme потеряна")
	}
	if gjson.GetBytes(clean, "provider.opencode-free-pool.npm").String() != "@ai-sdk/openai-compatible" {
		t.Fatal("V1-провайдер не добавлен")
	}
}

func TestNonDestructiveGuardRejectsForeignChanges(t *testing.T) {
	orig := `{"providers":{"opencode-go":{"canonical":"opencode-go"}},"theme":"dark"}`
	// Испорченный патч меняет theme — guard обязан отклонить.
	bad := `{"providers":{"opencode-go":{"canonical":"opencode-go"},"opencode-free-pool":{}},"theme":"light"}`
	if err := verifyNonDestructive(orig, bad, 2, ProviderID); err == nil {
		t.Fatal("guard должен отклонять изменение чужих секций")
	}
	// Испорченный патч меняет встроенного провайдера — отклоняется.
	bad2 := `{"providers":{"opencode-go":{"canonical":"hacked"},"opencode-free-pool":{}},"theme":"dark"}`
	if err := verifyNonDestructive(orig, bad2, 2, ProviderID); err == nil {
		t.Fatal("guard должен отклонять изменение встроенного провайдера")
	}
	// Корректный патч проходит.
	good := `{"providers":{"opencode-go":{"canonical":"opencode-go"},"opencode-free-pool":{"canonical":"opencode-go"}},"theme":"dark"}`
	if err := verifyNonDestructive(orig, good, 2, ProviderID); err != nil {
		t.Fatalf("корректный патч отклонён: %v", err)
	}
}

func TestFixDuplicateCommas(t *testing.T) {
	in := "{\n  \"a\": 1,\n  ,\"b\": 2,\n  \"s\": \"x,,y // , /* ,\", // коммент, ,\n  /* блок, , */\n  \"c\": 3,\n}\n"
	out := fixDuplicateCommas(in)
	clean := jsonc.ToJSON([]byte(out))
	if !gjson.ValidBytes(clean) {
		t.Fatalf("после нормализации невалидный JSONC:\n%s", out)
	}
	if gjson.GetBytes(clean, "a").Int() != 1 || gjson.GetBytes(clean, "b").Int() != 2 || gjson.GetBytes(clean, "c").Int() != 3 {
		t.Fatalf("значения повреждены:\n%s", out)
	}
	if gjson.GetBytes(clean, "s").String() != "x,,y // , /* ," {
		t.Fatalf("строка повреждена: %q", gjson.GetBytes(clean, "s").String())
	}
	if !strings.Contains(out, "// коммент, ,") || !strings.Contains(out, "/* блок, , */") {
		t.Fatalf("комментарии повреждены:\n%s", out)
	}
	// Одиночная висячая запятая сохраняется.
	if !strings.Contains(out, "\"c\": 3,\n}") {
		t.Fatalf("висячая запятая потеряна:\n%s", out)
	}
}

func TestTrailingCommasV1AndV2(t *testing.T) {
	v1 := `{
  // комментарий в V1
  "provider": {
    "opencode-go": {
      "name": "Paid Go",
      "options": { "apiKey": "sk-paid-go" },
    },
  },
  "theme": "dark",
}
`
	p1 := writeTemp(t, "opencode.jsonc", v1)
	res1, err := ApplyPatch(p1, PatchOptions{BaseURL: "http://127.0.0.1:18080/pool/go/v1", APIKey: "tok", SyncModels: true, Models: []ModelInfo{{ID: "m1"}}})
	if err != nil {
		t.Fatalf("V1 trailing commas: %v", err)
	}
	if res1.Version != 1 {
		t.Fatalf("version=%d", res1.Version)
	}
	raw1 := mustRead(t, p1)
	clean1 := jsonc.ToJSON(raw1)
	if !gjson.ValidBytes(clean1) {
		t.Fatalf("V1 после патча невалиден:\n%s", string(raw1))
	}
	if !strings.Contains(string(raw1), "комментарий в V1") {
		t.Fatal("комментарий V1 потерян")
	}
	if gjson.GetBytes(clean1, "provider.opencode-go.options.apiKey").String() != "sk-paid-go" {
		t.Fatal("встроенный opencode-go повреждён")
	}
	if gjson.GetBytes(clean1, "provider.opencode-free-pool.options.baseURL").String() != "http://127.0.0.1:18080/pool/go/v1" {
		t.Fatal("V1 провайдер не прописан")
	}
	if gjson.GetBytes(clean1, "theme").String() != "dark" {
		t.Fatal("theme потерян")
	}
	// Идемпотентность на trailing-comma документе.
	res1b, err := ApplyPatch(p1, PatchOptions{BaseURL: "http://127.0.0.1:18080/pool/go/v1", APIKey: "tok", SyncModels: true, Models: []ModelInfo{{ID: "m1"}}})
	if err != nil {
		t.Fatalf("повторный V1: %v", err)
	}
	if res1b.Changed {
		t.Fatal("повторный патч V1 не должен менять файл")
	}

	v2 := `{
  // комментарий в V2
  "providers": {
    "opencode-go": {
      "canonical": "opencode-go",
    },
  },
}
`
	p2 := writeTemp(t, "opencode.jsonc", v2)
	res2, err := ApplyPatch(p2, PatchOptions{BaseURL: "http://127.0.0.1:18080/pool/go/v1", APIKey: "tok", Canonical: "opencode-go"})
	if err != nil {
		t.Fatalf("V2 trailing commas: %v", err)
	}
	if res2.Version != 2 {
		t.Fatalf("version=%d", res2.Version)
	}
	raw2 := mustRead(t, p2)
	clean2 := jsonc.ToJSON(raw2)
	if !gjson.ValidBytes(clean2) {
		t.Fatalf("V2 после патча невалиден:\n%s", string(raw2))
	}
	if gjson.GetBytes(clean2, "providers.opencode-free-pool.settings.baseURL").String() == "" {
		t.Fatal("V2 настройки не записаны")
	}
	if gjson.GetBytes(clean2, "providers.opencode-go.canonical").String() != "opencode-go" {
		t.Fatal("встроенный providers.opencode-go повреждён")
	}
	if !strings.Contains(string(raw2), "комментарий в V2") {
		t.Fatal("комментарий V2 потерян")
	}
}
