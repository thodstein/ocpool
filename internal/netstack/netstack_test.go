package netstack

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWakeDetectorJump(t *testing.T) {
	resumes := 0
	w := NewWakeDetector(func() { resumes++ }).WithThreshold(30 * time.Second)
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if w.Tick(base) {
		t.Fatal("первый тик не должен быть пробуждением")
	}
	if w.Tick(base.Add(5 * time.Second)) {
		t.Fatal("обычный тик не пробуждение")
	}
	if !w.Tick(base.Add(5*time.Second + 2*time.Hour)) {
		t.Fatal("скачок на 2 часа должен быть пробуждением")
	}
	if resumes != 1 {
		t.Fatalf("onResume вызван %d раз", resumes)
	}
}

func TestTransportCachingAndRebuild(t *testing.T) {
	m := NewManager(false)
	t1, err := m.Get(TransportConfig{Key: "acc1"})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := m.Get(TransportConfig{Key: "acc1"})
	if err != nil {
		t.Fatal(err)
	}
	if t1 != t2 {
		t.Fatal("транспорт должен переиспользоваться")
	}
	// Смена прокси -> пересборка.
	t3, err := m.Get(TransportConfig{Key: "acc1", ProxyURL: "socks5://127.0.0.1:1080"})
	if err != nil {
		t.Fatal(err)
	}
	if t3 == t1 {
		t.Fatal("при смене прокси транспорт должен пересобраться")
	}
	// Другой ключ — другой транспорт (изоляция).
	t4, err := m.Get(TransportConfig{Key: "acc2"})
	if err != nil {
		t.Fatal(err)
	}
	if t4 == t3 {
		t.Fatal("транспорты разных ключей не должны совпадать")
	}
	m.CloseAll()
}

func TestBuildTransportSchemes(t *testing.T) {
	cases := []struct {
		name string
		cfg  TransportConfig
	}{
		{"direct", TransportConfig{Key: "k"}},
		{"http-proxy", TransportConfig{Key: "k", ProxyURL: "http://user:pass@127.0.0.1:8080"}},
		{"socks5", TransportConfig{Key: "k", ProxyURL: "socks5://127.0.0.1:1080"}},
		{"socks5h", TransportConfig{Key: "k", ProxyURL: "socks5h://127.0.0.1:1080"}},
		{"utls-direct", TransportConfig{Key: "k", UseUTLS: true}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tp, err := buildTransport(c.cfg, false)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			if tp == nil {
				t.Fatal("nil transport")
			}
		})
	}
	if _, err := buildTransport(TransportConfig{Key: "k", ProxyURL: "ftp://x"}, false); err == nil {
		t.Fatal("неподдерживаемая схема должна давать ошибку")
	}
}

func TestIPCheckParsing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			_, _ = w.Write([]byte(`{"ip":"203.0.113.7"}`))
		case "/ip":
			_, _ = w.Write([]byte("198.51.100.9\n"))
		case "/trace":
			_, _ = w.Write([]byte("fl=1\nip=192.0.2.5\nloc=DE\n"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	old1, old2, old3 := endpointIPify, endpointIfconfig, endpointCFTrace
	endpointIPify = srv.URL + "/json"
	endpointIfconfig = srv.URL + "/ip"
	endpointCFTrace = srv.URL + "/trace"
	defer func() {
		endpointIPify, endpointIfconfig, endpointCFTrace = old1, old2, old3
	}()

	info, err := CheckIPWithClient(context.Background(), srv.Client())
	if err != nil {
		t.Fatalf("CheckIP: %v", err)
	}
	if info.IP != "203.0.113.7" || info.Source != "api.ipify.org" {
		t.Fatalf("unexpected info: %+v", info)
	}

	// Если ipify недоступен — отрабатывает ifconfig.
	endpointIPify = "http://127.0.0.1:1/down"
	info2, err := CheckIPWithClient(context.Background(), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if info2.IP != "198.51.100.9" {
		t.Fatalf("ifconfig fallback: %+v", info2)
	}

	// Если и ifconfig недоступен — trace с страной.
	endpointIfconfig = "http://127.0.0.1:1/down"
	info3, err := CheckIPWithClient(context.Background(), srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if info3.IP != "192.0.2.5" || info3.Country != "DE" {
		t.Fatalf("trace fallback: %+v", info3)
	}
}
