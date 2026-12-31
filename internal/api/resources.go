package api

import (
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/netstack"
	"ocpool/internal/proxy"
	"ocpool/internal/storage"
)

// ---------------- Pools ----------------

func (s *Server) listPools(w http.ResponseWriter, r *http.Request) {
	pools, err := s.deps.Store.ListPools(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if pools == nil {
		pools = []*storage.Pool{}
	}
	writeJSON(w, 200, pools)
}

func (s *Server) getPool(w http.ResponseWriter, r *http.Request) {
	p, err := s.deps.Store.GetPool(r.Context(), pathID(r, "id"))
	if err != nil {
		writeError(w, 404, "пул не найден")
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) createPool(w http.ResponseWriter, r *http.Request) {
	var p storage.Pool
	if err := decodeLenient(r, &p); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	if strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.UpstreamBaseURL) == "" {
		writeError(w, 400, "name и upstream_base_url обязательны")
		return
	}
	if p.ID == "" {
		p.ID = crypto.RandomID("pool_")
	}
	if p.ProviderID == "" {
		p.ProviderID = "opencode-free-pool"
	}
	if err := s.deps.Store.CreatePool(r.Context(), &p); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.deps.Engine.Invalidate(p.ID)
	writeJSON(w, 201, p)
}

func (s *Server) updatePool(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	p, err := s.deps.Store.GetPool(r.Context(), id)
	if err != nil {
		writeError(w, 404, "пул не найден")
		return
	}
	if err := decodeLenient(r, p); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	p.ID = id
	if err := s.deps.Store.UpdatePool(r.Context(), p); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.deps.Engine.Invalidate(id)
	writeJSON(w, 200, p)
}

func (s *Server) deletePool(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	if id == "go" || id == "zen" {
		writeError(w, 400, "встроенный пул нельзя удалить; его можно отключить")
		return
	}
	if err := s.deps.Store.DeletePool(r.Context(), id); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.deps.Engine.Invalidate("")
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) setDefaultPool(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	if err := s.deps.Store.SetDefaultPool(r.Context(), id); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.deps.Engine.Invalidate("")
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------------- Accounts ----------------

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	poolID := r.URL.Query().Get("pool_id")
	accs, err := s.deps.Store.ListAccounts(r.Context(), poolID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if accs == nil {
		accs = []*storage.Account{}
	}
	rt := s.deps.Engine.RuntimeSnapshot()
	for _, a := range accs {
		if x, ok := rt[a.ID]; ok {
			a.InFlight = x.InFlight
			a.WindowRequests = x.WindowRequests
			a.CooldownRemain = x.CooldownRemain
		}
	}
	writeJSON(w, 200, accs)
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request) {
	a, err := s.deps.Store.GetAccount(r.Context(), pathID(r, "id"))
	if err != nil {
		writeError(w, 404, "аккаунт не найден")
		return
	}
	if x, ok := s.deps.Engine.RuntimeSnapshot()[a.ID]; ok {
		a.InFlight = x.InFlight
		a.WindowRequests = x.WindowRequests
		a.CooldownRemain = x.CooldownRemain
	}
	writeJSON(w, 200, a)
}

func (s *Server) createAccount(w http.ResponseWriter, r *http.Request) {
	var in storage.AccountInput
	if err := decodeLenient(r, &in); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	a, err := s.deps.Store.CreateAccount(r.Context(), in)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.deps.Engine.Invalidate(in.PoolID)
	writeJSON(w, 201, a)
}

func (s *Server) updateAccount(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var in storage.UpdateAccountInput
	if err := decodeLenient(r, &in); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	a, err := s.deps.Store.UpdateAccount(r.Context(), id, in)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if a != nil {
		s.deps.Engine.Invalidate(a.PoolID)
	}
	writeJSON(w, 200, a)
}

func (s *Server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	a, _ := s.deps.Store.GetAccount(r.Context(), id)
	if err := s.deps.Store.DeleteAccount(r.Context(), id); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if a != nil {
		s.deps.Engine.Invalidate(a.PoolID)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

type bulkAccountsReq struct {
	PoolID string `json:"pool_id"`
	Text   string `json:"text"`
}

func (s *Server) bulkAccounts(w http.ResponseWriter, r *http.Request) {
	var req bulkAccountsReq
	if err := decodeLenient(r, &req); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	if req.PoolID == "" {
		writeError(w, 400, "pool_id обязателен")
		return
	}
	lines := parseAccountLines(req.Text)
	res, err := s.deps.Store.BulkCreateAccounts(r.Context(), req.PoolID, lines)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	s.deps.Engine.Invalidate(req.PoolID)
	writeJSON(w, 200, res)
}

// parseAccountLines разбирает строки: ключ; label,key; label,key,proxy_uri (CSV).
func parseAccountLines(text string) []storage.BulkAccountLine {
	var out []storage.BulkAccountLine
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := splitCSVLine(line)
		switch len(fields) {
		case 1:
			out = append(out, storage.BulkAccountLine{Key: fields[0]})
		case 2:
			// Могло быть "key,proxy_uri" если первое похоже на ключ? По ТЗ: label,key.
			out = append(out, storage.BulkAccountLine{Label: fields[0], Key: fields[1]})
		default:
			out = append(out, storage.BulkAccountLine{Label: fields[0], Key: fields[1], ProxyURI: fields[2]})
		}
	}
	return out
}

func splitCSVLine(line string) []string {
	if !strings.Contains(line, ",") {
		return []string{strings.TrimSpace(line)}
	}
	rd := csv.NewReader(strings.NewReader(line))
	rd.FieldsPerRecord = -1
	rec, err := rd.Read()
	if err != nil {
		return strings.Split(line, ",")
	}
	for i := range rec {
		rec[i] = strings.TrimSpace(rec[i])
	}
	return rec
}

func (s *Server) resetCooldown(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	// Сначала сбрасываем автообученный RPM-лимит в памяти движка: иначе
	// отложенный flush метрик может вернуть старое значение в БД уже после сброса.
	if s.deps.Engine != nil {
		s.deps.Engine.ResetAccountRuntime(id)
	}
	if err := s.deps.Store.ResetCooldown(r.Context(), id); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if a, err := s.deps.Store.GetAccount(r.Context(), id); err == nil {
		s.deps.Engine.Invalidate(a.PoolID)
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// testAccount выполняет реальный лёгкий запрос к upstream для проверки ключа.
func (s *Server) testAccount(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	id := pathID(r, "id")
	acc, err := s.deps.Store.GetAccount(ctx, id)
	if err != nil {
		writeError(w, 404, "аккаунт не найден")
		return
	}
	pool, err := s.deps.Store.GetPool(ctx, acc.PoolID)
	if err != nil {
		writeError(w, 400, "пул не найден")
		return
	}
	proxyURL, _, _ := proxy.ResolveProxyURL(ctx, s.deps.Store, acc)
	tp, err := s.deps.Net.Get(netstack.TransportConfig{Key: "test-" + acc.ID, ProxyURL: proxyURL})
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "message": "транспорт: " + err.Error()})
		return
	}
	client := &http.Client{Transport: tp, Timeout: 25 * time.Second}
	url := strings.TrimRight(pool.UpstreamBaseURL, "/") + "/models"
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+acc.APIKey)
	req.Header.Set("X-Api-Key", acc.APIKey)
	req.Header.Set("User-Agent", "opencode/2.0.21")
	start := time.Now()
	resp, err := client.Do(req)
	ttfb := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "ttfb_ms": ttfb, "message": err.Error()})
		return
	}
	defer resp.Body.Close()
	ok := resp.StatusCode < 400
	headers := map[string]string{}
	for _, k := range []string{"x-ratelimit-limit-requests", "x-ratelimit-remaining-requests", "x-ratelimit-reset-requests"} {
		if v := resp.Header.Get(k); v != "" {
			headers[k] = v
		}
	}
	msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
	if !ok {
		msg = "ключ отклонён: HTTP " + fmt.Sprint(resp.StatusCode)
	}
	writeJSON(w, 200, map[string]any{
		"ok": ok, "status": resp.StatusCode, "ttfb_ms": ttfb,
		"message": msg, "headers": headers,
	})
}

// ---------------- Proxies ----------------

func (s *Server) listProxies(w http.ResponseWriter, r *http.Request) {
	ps, err := s.deps.Store.ListProxies(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if ps == nil {
		ps = []*storage.ProxyNode{}
	}
	writeJSON(w, 200, ps)
}

func (s *Server) getProxy(w http.ResponseWriter, r *http.Request) {
	p, err := s.deps.Store.GetProxy(r.Context(), pathID(r, "id"))
	if err != nil {
		writeError(w, 404, "прокси не найден")
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) createProxy(w http.ResponseWriter, r *http.Request) {
	var in storage.ProxyInput
	if err := decodeLenient(r, &in); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	p, err := s.deps.Store.CreateProxy(r.Context(), in)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, p)
}

func (s *Server) updateProxy(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var in storage.UpdateProxyInput
	if err := decodeLenient(r, &in); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	p, err := s.deps.Store.UpdateProxy(r.Context(), id, in)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, p)
}

func (s *Server) deleteProxy(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.DeleteProxy(r.Context(), pathID(r, "id")); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

type bulkProxiesReq struct {
	Text string `json:"text"`
}

func (s *Server) bulkProxies(w http.ResponseWriter, r *http.Request) {
	var req bulkProxiesReq
	if err := decodeLenient(r, &req); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	var uris []string
	for _, line := range strings.Split(req.Text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			uris = append(uris, line)
		}
	}
	created, skipped, errs := s.deps.Store.BulkCreateProxies(r.Context(), uris, nil)
	writeJSON(w, 200, map[string]any{"created": created, "skipped": skipped, "errors": errs})
}

func (s *Server) testAllProxies(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 180*time.Second)
	defer cancel()
	proxies, err := s.deps.Store.ListProxies(ctx)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	type result struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		OK          bool   `json:"ok"`
		IP          string `json:"ip,omitempty"`
		Country     string `json:"country,omitempty"`
		LatencyMS   int64  `json:"latency_ms,omitempty"`
		Error       string `json:"error,omitempty"`
		DuplicateOf string `json:"duplicate_of,omitempty"`
	}
	results := make([]result, len(proxies))
	sem := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, p := range proxies {
		wg.Add(1)
		go func(i int, p *storage.ProxyNode) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res := result{ID: p.ID, Name: p.Name}
			proxyURL := ""
			switch p.Protocol {
			case "http", "https", "socks5", "socks5h":
				proxyURL = p.URI
			default:
				if p.LocalPort != nil {
					proxyURL = fmt.Sprintf("http://127.0.0.1:%d", *p.LocalPort)
				}
			}
			if proxyURL == "" && p.Protocol != "direct" {
				res.Error = "не выделен local_port (sing-box не пересобран?)"
				results[i] = res
				return
			}
			tp, err := s.deps.Net.Get(netstack.TransportConfig{Key: "ipcheck-" + p.ID, ProxyURL: proxyURL})
			if err != nil {
				res.Error = err.Error()
				results[i] = res
				return
			}
			// Короткий таймаут на прокси, чтобы мёртвые узлы не тормозили test-all.
			pctx, pcancel := context.WithTimeout(ctx, 12*time.Second)
			start := time.Now()
			info, err := netstack.CheckIP(pctx, tp)
			pcancel()
			res.LatencyMS = time.Since(start).Milliseconds()
			if err != nil {
				res.Error = err.Error()
				_ = s.deps.Store.UpdateProxyCheck(ctx, p.ID, "", "", 0, "UNHEALTHY")
				results[i] = res
				return
			}
			res.OK = true
			res.IP = info.IP
			res.Country = info.Country
			_ = s.deps.Store.UpdateProxyCheck(ctx, p.ID, info.IP, info.Country, int(res.LatencyMS), "HEALTHY")
			results[i] = res
		}(i, p)
	}
	wg.Wait()

	// Поиск дубликатов IP.
	firstByIP := map[string]string{}
	for i := range results {
		if results[i].IP == "" {
			continue
		}
		if id, ok := firstByIP[results[i].IP]; ok {
			results[i].DuplicateOf = id
		} else {
			firstByIP[results[i].IP] = results[i].ID
		}
	}
	writeJSON(w, 200, map[string]any{"results": results})
}
