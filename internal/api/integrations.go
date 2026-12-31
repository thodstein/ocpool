package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"ocpool/internal/config"
	"ocpool/internal/opencode"
	"ocpool/internal/singbox"
	"ocpool/internal/storage"
)

// ---------------- sing-box ----------------

func (s *Server) singboxStatus(w http.ResponseWriter, r *http.Request) {
	if s.deps.Singbox == nil {
		writeJSON(w, 200, map[string]any{"installed": false, "running": false, "flavor": "official"})
		return
	}
	writeJSON(w, 200, s.deps.Singbox.Status())
}

type singboxInstallReq struct {
	Flavor string `json:"flavor"`
}

func (s *Server) singboxInstall(w http.ResponseWriter, r *http.Request) {
	if s.deps.Singbox == nil {
		writeError(w, 503, "singbox менеджер не инициализирован")
		return
	}
	var req singboxInstallReq
	_ = decodeLenient(r, &req)
	if req.Flavor != "" {
		s.deps.Singbox.SetFlavor(req.Flavor)
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)
	send := func(stage string, pct int, msg string) {
		b, _ := json.Marshal(map[string]any{"stage": stage, "percent": pct, "message": msg})
		fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	send("start", 0, "Начинаем установку ядра sing-box")
	_, err := s.deps.Singbox.EnsureCore(r.Context(), func(stage string, pct int) {
		send(stage, pct, stage)
	})
	if err != nil {
		send("error", 0, err.Error())
		return
	}
	// После установки сразу собираем конфиг из существующих прокси.
	if err := s.rebuildSingboxConfig(r.Context()); err != nil {
		send("warn", 100, "Ядро установлено, но конфиг не собран: "+err.Error())
	}
	send("done", 100, "Установка завершена")
}

func (s *Server) singboxRestart(w http.ResponseWriter, r *http.Request) {
	if s.deps.Singbox == nil {
		writeError(w, 503, "singbox недоступен")
		return
	}
	var req singboxInstallReq
	_ = decodeLenient(r, &req)
	if req.Flavor != "" {
		s.deps.Singbox.SetFlavor(req.Flavor)
	}
	if err := s.rebuildSingboxConfig(r.Context()); err != nil {
		writeError(w, 400, "Конфиг не прошёл проверку: "+err.Error())
		return
	}
	if err := s.deps.Singbox.Restart(r.Context()); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, s.deps.Singbox.Status())
}

func (s *Server) singboxStart(w http.ResponseWriter, r *http.Request) {
	if s.deps.Singbox == nil {
		writeError(w, 503, "singbox недоступен")
		return
	}
	if err := s.rebuildSingboxConfig(r.Context()); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if err := s.deps.Singbox.Start(r.Context()); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, s.deps.Singbox.Status())
}

func (s *Server) singboxStop(w http.ResponseWriter, r *http.Request) {
	if s.deps.Singbox == nil {
		writeError(w, 503, "singbox недоступен")
		return
	}
	if err := s.deps.Singbox.Stop(); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, s.deps.Singbox.Status())
}

// RebuildSingboxConfig — экспортированная обёртка для запуска из main.
func (s *Server) RebuildSingboxConfig(ctx context.Context) error {
	return s.rebuildSingboxConfig(ctx)
}

// opencodeDrift — GET /api/v1/opencode/drift: Zen Model Drift Detection.
func (s *Server) opencodeDrift(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	det, err := opencode.Detect(nil)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	path := r.URL.Query().Get("path")
	if path == "" {
		path = det.RecommendedPath
	}
	poolID := r.URL.Query().Get("pool_id")
	if poolID == "" {
		poolID = "go"
	}
	pool, err := s.deps.Store.GetPool(ctx, poolID)
	if err != nil {
		writeError(w, 400, "пул не найден")
		return
	}
	cfgModels, _ := opencode.ReadConfigModels(path, opencode.ProviderID)
	upstream, err := s.fetchPoolModels(ctx, pool)
	if err != nil {
		writeError(w, 502, "не удалось получить список моделей: "+err.Error())
		return
	}
	var upIDs []string
	for _, m := range upstream {
		upIDs = append(upIDs, m.ID)
	}
	drift := opencode.CompareModels(cfgModels, upIDs)
	drift.UpstreamModels = upIDs
	writeJSON(w, 200, drift)
}

// rebuildSingboxConfig парсит все sidecar-прокси, выделяет порты, генерирует
// и валидирует конфиг, затем сохраняет локальные порты в БД.
func (s *Server) rebuildSingboxConfig(ctx context.Context) error {
	if s.deps.Singbox == nil {
		return nil
	}
	proxies, err := s.deps.Store.ListProxies(ctx)
	if err != nil {
		return err
	}
	var nodes []*singbox.Node
	// nodeProxyIDs[i] — ID прокси, которому соответствует nodes[i] (параллельный массив,
	// чтобы не сбивать сопоставление при пропуске нераспарсенных URI).
	var nodeProxyIDs []string

	for _, p := range proxies {
		if !isSidecarProtocol(p.Protocol) {
			continue
		}
		node, perr := singbox.ParseURI(p.URI)
		if perr != nil {
			// Битая ссылка не должна валить весь конфиг — пропускаем.
			continue
		}
		if p.LocalPort != nil && *p.LocalPort > 0 {
			node.LocalPort = *p.LocalPort
		}
		nodes = append(nodes, node)
		nodeProxyIDs = append(nodeProxyIDs, p.ID)
	}

	if len(nodes) == 0 {
		return nil
	}
	if err := s.deps.Singbox.ApplyNodes(ctx, nodes); err != nil {
		return err
	}
	// ApplyNodes выделил порты нодам — сохраняем их в БД для каждого прокси.
	for i, n := range nodes {
		if i >= len(nodeProxyIDs) || n.LocalPort <= 0 {
			continue
		}
		port := n.LocalPort
		if _, uerr := s.deps.Store.UpdateProxy(ctx, nodeProxyIDs[i], storage.UpdateProxyInput{LocalPort: &port}); uerr != nil {
			s.log.Warn("persist proxy local_port", "proxy", nodeProxyIDs[i], "err", uerr)
		}
	}
	return nil
}

func isSidecarProtocol(proto string) bool {
	switch proto {
	case "vless", "vmess", "trojan", "ss", "hy2", "hysteria2", "tuic", "wg", "awg", "masque":
		return true
	}
	return false
}

// ---------------- OpenCode ----------------

func (s *Server) opencodeDetect(w http.ResponseWriter, r *http.Request) {
	var extra []string
	for _, p := range r.URL.Query()["path"] {
		if p != "" {
			extra = append(extra, p)
		}
	}
	res, err := opencode.Detect(extra)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) opencodeBackups(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		writeError(w, 400, "path обязателен")
		return
	}
	writeJSON(w, 200, opencode.ListBackups(path))
}

type opencodeSyncReq struct {
	Path      string `json:"path"`
	DryRun    bool   `json:"dry_run"`
	PoolID    string `json:"pool_id"`
	BaseURL   string `json:"base_url"`
	APIKey    string `json:"api_key"`
	Canonical string `json:"canonical"`
}

func (s *Server) opencodeSync(w http.ResponseWriter, r *http.Request) {
	var req opencodeSyncReq
	if err := decodeLenient(r, &req); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	if req.Path == "" {
		// Автовыбор рекомендованного пути.
		det, err := opencode.Detect(nil)
		if err != nil || det.RecommendedPath == "" {
			writeError(w, 400, "не найден путь конфига OpenCode")
			return
		}
		req.Path = det.RecommendedPath
	}

	poolID := req.PoolID
	if poolID == "" {
		poolID = "go"
	}
	pool, err := s.deps.Store.GetPool(r.Context(), poolID)
	if err != nil {
		writeError(w, 400, "пул не найден: "+poolID)
		return
	}

	token, _ := s.deps.Store.GetSetting(r.Context(), storage.SettingLocalProxyToken, "")
	baseURL := req.BaseURL
	if baseURL == "" {
		baseURL = s.publicBaseURL(r) + "/pool/" + pool.ID + "/v1"
	}
	apiKey := req.APIKey
	if apiKey == "" {
		apiKey = token
	}
	canonical := req.Canonical
	if canonical == "" {
		if pool.ID == "zen" {
			canonical = "opencode"
		} else {
			canonical = "opencode-go"
		}
	}

	// Для V1 пробуем получить модели (best-effort, прямой клиент).
	var models []opencode.ModelInfo
	if ms, err := s.fetchPoolModels(r.Context(), pool); err == nil {
		models = ms
	}

	opts := opencode.PatchOptions{
		BaseURL: baseURL, APIKey: apiKey, Canonical: canonical,
		Models: models, SyncModels: len(models) > 0,
	}

	var res *opencode.PatchResult
	if req.DryRun {
		res, err = opencode.PreviewPatch(req.Path, opts)
	} else {
		res, err = opencode.ApplyPatch(req.Path, opts)
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	if !req.DryRun && s.deps.OnOpenCodeSynced != nil {
		s.deps.OnOpenCodeSynced()
	}
	writeJSON(w, 200, res)
}

func (s *Server) opencodeRollback(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path       string `json:"path"`
		BackupPath string `json:"backup_path"`
		ProviderID string `json:"provider_id"`
	}
	if err := decodeLenient(r, &req); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	if req.Path == "" {
		writeError(w, 400, "path обязателен")
		return
	}
	var err error
	if req.BackupPath != "" {
		err = opencode.RestoreBackup(req.Path, req.BackupPath)
	} else {
		_, err = opencode.RemoveProvider(req.Path, req.ProviderID)
	}
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// fetchPoolModels получает модели пула через первый активный ключ (best-effort).
// Для пула-маршрутизатора (есть источники) возвращает объединение карт моделей источников.
func (s *Server) fetchPoolModels(ctx context.Context, pool *storage.Pool) ([]opencode.ModelInfo, error) {
	if srcs, serr := s.deps.Store.ListSources(ctx, pool.ID); serr == nil && len(srcs) > 0 {
		seen := map[string]bool{}
		var out []opencode.ModelInfo
		for _, src := range srcs {
			if !src.Enabled || src.State == storage.StateInvalid || src.State == storage.StateDisabled {
				continue
			}
			for clientModel := range src.ModelMap {
				if seen[clientModel] {
					continue
				}
				seen[clientModel] = true
				out = append(out, opencode.ModelInfo{ID: clientModel, Name: clientModel})
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
		return out, nil
	}
	accs, err := s.deps.Store.ListAccounts(ctx, pool.ID)
	if err != nil || len(accs) == 0 {
		return nil, fmt.Errorf("нет ключей")
	}
	var key string
	for _, a := range accs {
		if a.APIKey != "" && a.State != storage.StateInvalid && a.State != storage.StateDisabled {
			key = a.APIKey
			break
		}
	}
	if key == "" && len(accs) > 0 {
		key = accs[0].APIKey
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	models, err := opencode.FetchUpstreamModels(cctx, pool.UpstreamBaseURL, key, nil)
	if err != nil {
		return nil, err
	}
	// Фри-пул (free_only): в провайдера OpenCode отдаём ТОЛЬКО бесплатные модели (-free),
	// чтобы не подсовывать платные модели в «OpenCode Free Pool».
	if pool.FreeOnly {
		free := make([]opencode.ModelInfo, 0, len(models))
		for _, m := range models {
			if config.IsFreeModelID(m.ID) {
				free = append(free, m)
			}
		}
		return free, nil
	}
	return models, nil
}

// publicBaseURL возвращает внешний базовый URL локального сервиса.
func (s *Server) publicBaseURL(r *http.Request) string {
	if r.Host != "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		return scheme + "://" + r.Host
	}
	port, _ := s.deps.Store.GetSetting(context.Background(), storage.SettingPort, "18080")
	return "http://127.0.0.1:" + port
}
