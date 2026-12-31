package netstack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// IPInfo — результат проверки внешнего IP.
type IPInfo struct {
	IP      string `json:"ip"`
	Country string `json:"country,omitempty"`
	Source  string `json:"source"`
}

// IP-эндпоинты по умолчанию (ТЗ: api.ipify.org, fallback ifconfig.me, 1.1.1.1 trace).
var (
	endpointIPify    = "https://api.ipify.org?format=json"
	endpointIfconfig = "https://ifconfig.me/ip"
	endpointCFTrace  = "https://1.1.1.1/cdn-cgi/trace"
)

// CheckIP определяет внешний IP и страну через последовательность источников:
// api.ipify.org -> ifconfig.me/ip -> 1.1.1.1/cdn-cgi/trace.
// Транспорт должен быть настроен на нужный прокси/ключ.
func CheckIP(ctx context.Context, tp *http.Transport) (*IPInfo, error) {
	client := &http.Client{Transport: tp, Timeout: 20 * time.Second}
	return CheckIPWithClient(ctx, client)
}

// CheckIPWithClient — вариант с готовым клиентом.
func CheckIPWithClient(ctx context.Context, client *http.Client) (*IPInfo, error) {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	if ip, err := fetchIPifyURL(ctx, client, endpointIPify); err == nil && ip != "" {
		return &IPInfo{IP: ip, Source: "api.ipify.org"}, nil
	}
	if ip, err := fetchIfconfigURL(ctx, client, endpointIfconfig); err == nil && ip != "" {
		return &IPInfo{IP: ip, Source: "ifconfig.me"}, nil
	}
	if info, err := fetchTraceURL(ctx, client, endpointCFTrace); err == nil && info.IP != "" {
		return info, nil
	}
	return nil, fmt.Errorf("не удалось определить внешний IP ни через один источник")
}

func httpGetBody(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "OCPool/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s вернул %d", url, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

type ipifyResponse struct {
	IP string `json:"ip"`
}

func fetchIPifyURL(ctx context.Context, client *http.Client, url string) (string, error) {
	body, err := httpGetBody(ctx, client, url, 4096)
	if err != nil {
		return "", err
	}
	var r ipifyResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return "", err
	}
	return strings.TrimSpace(r.IP), nil
}

func fetchIfconfigURL(ctx context.Context, client *http.Client, url string) (string, error) {
	body, err := httpGetBody(ctx, client, url, 4096)
	if err != nil {
		return "", err
	}
	ip := strings.TrimSpace(string(body))
	if ip == "" || len(ip) > 64 {
		return "", fmt.Errorf("некорректный ответ ifconfig.me")
	}
	return ip, nil
}

func fetchTraceURL(ctx context.Context, client *http.Client, url string) (*IPInfo, error) {
	body, err := httpGetBody(ctx, client, url, 8192)
	if err != nil {
		return nil, err
	}
	info := &IPInfo{Source: "1.1.1.1/cdn-cgi/trace"}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if k, v, ok := strings.Cut(line, "="); ok {
			switch k {
			case "ip":
				info.IP = v
			case "loc":
				info.Country = strings.ToUpper(v)
			}
		}
	}
	if info.IP == "" {
		return nil, fmt.Errorf("в trace отсутствует ip")
	}
	return info, nil
}
