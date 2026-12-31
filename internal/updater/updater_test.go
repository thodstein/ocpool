package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.0.1", "v1.0.0", 1},
		{"v1.0.0", "v1.0.1", -1},
		{"v2.0.0", "v1.9.9", 1},
		{"v1.0.0", "v1.0.0", 0},
		{"v1.0.0", "v1.0.0-dev", 1},
		{"v1.0.0-dev", "v1.0.0", -1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q,%q)=%d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestParseChecksums(t *testing.T) {
	data := []byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  ocpool-windows-amd64.exe\n" +
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb  ocpool-windows-amd64-console.exe\n")
	got := parseChecksums(data, "ocpool-windows-amd64.exe")
	if got != strings.Repeat("a", 64) {
		t.Fatalf("got %q", got)
	}
	if parseChecksums(data, "missing.exe") != "" {
		t.Fatal("missing should be empty")
	}
}

func newMockRelease(t *testing.T, exeContent []byte, checksumOverride string) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(exeContent)
	sumHex := hex.EncodeToString(sum[:])
	if checksumOverride != "" {
		sumHex = checksumOverride
	}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			if r.Header.Get("Authorization") != "Bearer secret-pat" {
				w.WriteHeader(401)
				return
			}
			rel := ghRelease{
				TagName: "v1.1.0",
				Body:    "## Изменения\n- тест",
				Assets: []ghAsset{
					{ID: 1, Name: AssetGUI, Size: int64(len(exeContent)), BrowserDownloadURL: srv.URL + "/dl/exe"},
					{ID: 2, Name: AssetSums, Size: 100},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case strings.HasSuffix(r.URL.Path, "/releases/assets/1"):
			if r.Header.Get("Accept") != "application/octet-stream" {
				w.WriteHeader(406)
				return
			}
			_, _ = w.Write(exeContent)
		case strings.HasSuffix(r.URL.Path, "/releases/assets/2"):
			_, _ = w.Write([]byte(sumHex + "  " + AssetGUI + "\n"))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestApplySuccessAndVerify(t *testing.T) {
	newExe := []byte("NEW-EXE-CONTENT-v1.1.0")
	srv := newMockRelease(t, newExe, "")
	dir := t.TempDir()
	exePath := filepath.Join(dir, "ocpool.exe")
	if err := os.WriteFile(exePath, []byte("OLD-EXE"), 0o700); err != nil {
		t.Fatal(err)
	}

	prepared := false
	spawned := ""
	svc := New("v1.0.0")
	svc.APIBase = srv.URL
	svc.Repo = "thodstein/ocpool"
	svc.Token = func(context.Context) string { return "secret-pat" }
	svc.ExePath = exePath
	svc.Hooks.Prepare = func() error { prepared = true; return nil }
	svc.Spawn = func(path, flag string) error {
		spawned = path + " " + flag
		return nil
	}

	info, err := svc.Check(context.Background())
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !info.UpdateAvailable || info.LatestVersion != "v1.1.0" {
		t.Fatalf("info=%+v", info)
	}

	var stages []string
	err = svc.Apply(context.Background(), func(stage string, pct int, msg string) {
		stages = append(stages, stage)
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !prepared {
		t.Fatal("Prepare не вызван")
	}
	if spawned != exePath+" "+CleanupFlag {
		t.Fatalf("spawn=%q", spawned)
	}
	got, _ := os.ReadFile(exePath)
	if string(got) != string(newExe) {
		t.Fatalf("exe не заменён: %q", got)
	}
	old, err := os.ReadFile(exePath + ".old")
	if err != nil || string(old) != "OLD-EXE" {
		t.Fatalf(".old: %q, %v", old, err)
	}
	if len(stages) == 0 || stages[len(stages)-1] != "done" {
		t.Fatalf("stages=%v", stages)
	}
}

func TestApplyRejectsBadSHA256(t *testing.T) {
	newExe := []byte("TAMPERED")
	srv := newMockRelease(t, newExe, strings.Repeat("0", 64))
	dir := t.TempDir()
	exePath := filepath.Join(dir, "ocpool.exe")
	_ = os.WriteFile(exePath, []byte("OLD-EXE"), 0o700)

	prepared := false
	spawned := false
	svc := New("v1.0.0")
	svc.APIBase = srv.URL
	svc.Repo = "thodstein/ocpool"
	svc.Token = func(context.Context) string { return "secret-pat" }
	svc.ExePath = exePath
	svc.Hooks.Prepare = func() error { prepared = true; return nil }
	svc.Spawn = func(string, string) error { spawned = true; return nil }

	err := svc.Apply(context.Background(), func(string, int, string) {})
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("ожидалась ошибка SHA256, получено %v", err)
	}
	if prepared || spawned {
		t.Fatal("при несовпадении SHA256 замена и Prepare не должны выполняться")
	}
	got, _ := os.ReadFile(exePath)
	if string(got) != "OLD-EXE" {
		t.Fatal("исходный exe изменён")
	}
	if _, err := os.Stat(exePath + ".new"); !os.IsNotExist(err) {
		t.Fatal(".new должен быть удалён")
	}
}

func TestNoUpdateWhenLatest(t *testing.T) {
	srv := newMockRelease(t, []byte("X"), "")
	svc := New("v1.1.0")
	svc.APIBase = srv.URL
	svc.Repo = "thodstein/ocpool"
	svc.Token = func(context.Context) string { return "secret-pat" }
	svc.ExePath = filepath.Join(t.TempDir(), "ocpool.exe")
	if err := svc.Apply(context.Background(), func(string, int, string) {}); err == nil {
		t.Fatal("ожидалась ошибка «последняя версия»")
	}
	info, err := svc.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.UpdateAvailable {
		t.Fatalf("не должно быть обновления: %+v", info)
	}
}
