package api

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"ocpool/internal/crypto"
	"ocpool/internal/storage"
)

type backupAccount struct {
	PoolID       string `json:"pool_id"`
	Label        string `json:"label"`
	APIKey       string `json:"api_key"`
	ProxyIndex   *int   `json:"proxy_index,omitempty"`
	ProxyMode    string `json:"proxy_mode"`
	Weight       int    `json:"weight"`
	RPMSoftLimit int    `json:"rpm_soft_limit"`
}

type backupProxy struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	URI      string `json:"uri"`
}

type backupSubscription struct {
	Name            string `json:"name"`
	URL             string `json:"url"`
	AutoUpdateHours int    `json:"auto_update_hours"`
}

type backupSettings struct {
	Values      map[string]string `json:"values"`
	GithubToken string            `json:"github_token,omitempty"`
}

type backupData struct {
	Format        string               `json:"format"`
	Version       int                  `json:"version"`
	ExportedAt    time.Time            `json:"exported_at"`
	Pools         []*storage.Pool      `json:"pools"`
	Proxies       []backupProxy        `json:"proxies"`
	Accounts      []backupAccount      `json:"accounts"`
	Subscriptions []backupSubscription `json:"subscriptions"`
	Settings      backupSettings       `json:"settings"`
}

// backupExport шифрует портативный бэкап паролем (Argon2id + AES-256-GCM).
func (s *Server) backupExport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeLenient(r, &req); err != nil || len(req.Password) < 8 {
		writeError(w, 400, "пароль бэкапа обязателен (минимум 8 символов)")
		return
	}
	ctx := r.Context()
	data := backupData{Format: "ocpool-backup", Version: 1, ExportedAt: time.Now().UTC()}

	pools, err := s.deps.Store.ListPools(ctx)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	data.Pools = pools

	proxies, _ := s.deps.Store.ListProxies(ctx)
	proxyIndex := map[string]int{}
	for _, p := range proxies {
		proxyIndex[p.ID] = len(data.Proxies)
		data.Proxies = append(data.Proxies, backupProxy{Name: p.Name, Protocol: p.Protocol, URI: p.URI})
	}

	accounts, _ := s.deps.Store.ListAccounts(ctx, "")
	for _, a := range accounts {
		ba := backupAccount{
			PoolID: a.PoolID, Label: a.Label, APIKey: a.APIKey,
			ProxyMode: a.ProxyMode, Weight: a.Weight, RPMSoftLimit: a.RPMSoftLimit,
		}
		if a.ProxyID != nil {
			if idx, ok := proxyIndex[*a.ProxyID]; ok {
				i := idx
				ba.ProxyIndex = &i
			}
		}
		data.Accounts = append(data.Accounts, ba)
	}

	subs, _ := s.deps.Store.ListSubscriptions(ctx)
	for _, sub := range subs {
		data.Subscriptions = append(data.Subscriptions, backupSubscription{
			Name: sub.Name, URL: sub.URL, AutoUpdateHours: sub.AutoUpdateHours,
		})
	}

	allSettings, _ := s.deps.Store.GetAllSettings(ctx)
	data.Settings.Values = map[string]string{}
	for k, v := range allSettings {
		if k == storage.SettingGithubToken {
			continue
		}
		data.Settings.Values[k] = v
	}
	data.Settings.GithubToken = s.GitHubToken(ctx)

	plain, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	sealed, err := crypto.BackupSeal(plain, req.Password)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="ocpool-backup-`+time.Now().Format("20060102-150405")+`.ocpool-backup"`)
	w.WriteHeader(200)
	_, _ = w.Write(sealed)
}

// backupImport принимает multipart (file + password) или JSON {password, data_base64}.
func (s *Server) backupImport(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var sealed []byte
	var password string

	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeError(w, 400, "некорректный multipart: "+err.Error())
			return
		}
		password = r.FormValue("password")
		file, _, err := r.FormFile("file")
		if err != nil {
			writeError(w, 400, "файл бэкапа не передан")
			return
		}
		defer file.Close()
		sealed, err = io.ReadAll(io.LimitReader(file, 64<<20))
		if err != nil {
			writeError(w, 400, "ошибка чтения файла")
			return
		}
	} else {
		var req struct {
			Password string `json:"password"`
			Data     []byte `json:"data"`
		}
		if err := decodeLenient(r, &req); err != nil {
			writeError(w, 400, "некорректный JSON")
			return
		}
		password = req.Password
		sealed = req.Data
	}
	if len(sealed) == 0 || password == "" {
		writeError(w, 400, "нужны файл бэкапа и пароль")
		return
	}
	plain, err := crypto.BackupOpen(sealed, password)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	var data backupData
	if err := json.Unmarshal(plain, &data); err != nil {
		writeError(w, 400, "повреждённый бэкап: "+err.Error())
		return
	}

	result := map[string]any{"pools": 0, "accounts": 0, "proxies": 0, "skipped_accounts": 0, "errors": []string{}}
	errs := []string{}

	// Пулы: создаём/обновляем.
	for _, p := range data.Pools {
		if p == nil || p.ID == "" {
			continue
		}
		if _, err := s.deps.Store.GetPool(ctx, p.ID); err == nil {
			_ = s.deps.Store.UpdatePool(ctx, p)
		} else if err := s.deps.Store.CreatePool(ctx, p); err != nil {
			// Один default-пул: если конфликт is_default, создаём без флага.
			p.IsDefault = false
			if err2 := s.deps.Store.CreatePool(ctx, p); err2 != nil {
				errs = append(errs, "пул "+p.ID+": "+err2.Error())
				continue
			}
		}
		result["pools"] = result["pools"].(int) + 1
	}
	// Бэкап старой версии мог вернуть zen на legacy-эндпоинт — мигрируем сразу,
	// не дожидаясь перезапуска.
	if _, err := s.deps.Store.MigrateZenPool(ctx); err != nil {
		errs = append(errs, "миграция zen: "+err.Error())
	}

	// Прокси.
	newProxyIDs := make([]string, len(data.Proxies))
	for i, bp := range data.Proxies {
		p, err := s.deps.Store.CreateProxy(ctx, storage.ProxyInput{Name: bp.Name, URI: bp.URI, Protocol: bp.Protocol})
		if err != nil {
			errs = append(errs, "прокси "+bp.Name+": "+err.Error())
			continue
		}
		newProxyIDs[i] = p.ID
		result["proxies"] = result["proxies"].(int) + 1
	}

	// Аккаунты.
	for _, ba := range data.Accounts {
		in := storage.AccountInput{
			PoolID: ba.PoolID, Label: ba.Label, APIKey: ba.APIKey,
			ProxyMode: ba.ProxyMode, Weight: ba.Weight, RPMSoftLimit: ba.RPMSoftLimit,
		}
		if ba.ProxyIndex != nil && *ba.ProxyIndex >= 0 && *ba.ProxyIndex < len(newProxyIDs) && newProxyIDs[*ba.ProxyIndex] != "" {
			id := newProxyIDs[*ba.ProxyIndex]
			in.ProxyID = &id
		}
		if _, err := s.deps.Store.CreateAccount(ctx, in); err != nil {
			if err == storage.ErrDuplicateKey {
				result["skipped_accounts"] = result["skipped_accounts"].(int) + 1
			} else {
				errs = append(errs, "аккаунт "+ba.Label+": "+err.Error())
			}
			continue
		}
		result["accounts"] = result["accounts"].(int) + 1
	}

	// Подписки.
	for _, bs := range data.Subscriptions {
		if _, err := s.deps.Store.CreateSubscription(ctx, bs.Name, bs.URL, bs.AutoUpdateHours); err != nil {
			errs = append(errs, "подписка "+bs.Name+": "+err.Error())
		}
	}

	// Настройки (несекретные + github_token шифруется заново).
	updates := map[string]string{}
	for k, v := range data.Settings.Values {
		if secretSettings[k] || k == storage.SettingAdminPassword {
			continue
		}
		updates[k] = v
	}
	if len(updates) > 0 {
		_ = s.deps.Store.SetSettings(ctx, updates)
	}
	if data.Settings.GithubToken != "" {
		if enc, err := s.cipher().EncryptString(data.Settings.GithubToken); err == nil {
			_ = s.deps.Store.SetSetting(ctx, storage.SettingGithubToken, "enc:"+hexEncode(enc))
		}
	}
	s.deps.Engine.Invalidate("")
	if s.deps.OnSettingsChanged != nil {
		s.deps.OnSettingsChanged(ctx)
	}
	result["errors"] = errs
	writeJSON(w, 200, result)
}

// diagnosticsBundle формирует ZIP с логами и конфигурацией без секретов.
func (s *Server) diagnosticsBundle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="ocpool-diagnostics.zip"`)
	zw := zip.NewWriter(w)
	defer zw.Close()

	addJSON := func(name string, v any) {
		f, err := zw.Create(name)
		if err != nil {
			return
		}
		enc := json.NewEncoder(f)
		enc.SetIndent("", "  ")
		_ = enc.Encode(v)
	}
	addText := func(name, text string) {
		if f, err := zw.Create(name); err == nil {
			_, _ = f.Write([]byte(text))
		}
	}

	// Версия и окружение.
	addText("version.txt", "version="+s.deps.Version+"\n"+runtime.Version()+" "+runtime.GOOS+"/"+runtime.GOARCH+"\n")
	addJSON("runtime.json", map[string]any{
		"go": runtime.Version(), "os": runtime.GOOS, "arch": runtime.GOARCH,
		"uptime_sec": int64(time.Since(s.startedAt).Seconds()),
	})

	// Настройки без секретов.
	all, _ := s.deps.Store.GetAllSettings(ctx)
	redacted := map[string]string{}
	for k, v := range all {
		if secretSettings[k] {
			redacted[k] = "***"
		} else {
			redacted[k] = v
		}
	}
	addJSON("settings.json", redacted)

	// Пулы и аккаунты (ключи только в маске).
	pools, _ := s.deps.Store.ListPools(ctx)
	addJSON("pools.json", pools)
	accounts, _ := s.deps.Store.ListAccounts(ctx, "")
	type accView struct {
		ID         string  `json:"id"`
		PoolID     string  `json:"pool_id"`
		Label      string  `json:"label"`
		Mask       string  `json:"api_key_mask"`
		State      string  `json:"state"`
		LastError  any     `json:"last_error,omitempty"`
		Total      int64   `json:"total_requests"`
		Success    int64   `json:"success_requests"`
		EWMA       float64 `json:"ewma_ttfb_ms"`
		LearnedRPM int     `json:"learned_rpm_limit"`
		ProxyID    any     `json:"proxy_id,omitempty"`
	}
	var av []accView
	for _, a := range accounts {
		av = append(av, accView{
			ID: a.ID, PoolID: a.PoolID, Label: a.Label, Mask: a.APIKeyMask,
			State: a.State, LastError: a.LastError, Total: a.TotalRequests,
			Success: a.SuccessRequests, EWMA: a.EWMATTFBMs, LearnedRPM: a.LearnedRPMLimit,
			ProxyID: a.ProxyID,
		})
	}
	addJSON("accounts.json", av)

	// Прокси (URI в маске).
	proxies, _ := s.deps.Store.ListProxies(ctx)
	type proxyView struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Protocol   string `json:"protocol"`
		URIMasked  string `json:"uri_masked"`
		ExternalIP any    `json:"external_ip,omitempty"`
		Country    any    `json:"country_code,omitempty"`
		Status     string `json:"status"`
		LatencyMs  any    `json:"latency_ms,omitempty"`
	}
	var pv []proxyView
	for _, p := range proxies {
		pv = append(pv, proxyView{
			ID: p.ID, Name: p.Name, Protocol: p.Protocol,
			URIMasked: crypto.MaskSecret(p.URI), ExternalIP: p.ExternalIP,
			Country: p.CountryCode, Status: p.Status, LatencyMs: p.LatencyMs,
		})
	}
	addJSON("proxies.json", pv)

	if s.deps.Singbox != nil {
		addJSON("singbox_status.json", s.deps.Singbox.Status())
	}

	// Хвост лога (последние 2 МБ).
	if s.deps.Paths != nil && s.deps.Paths.LogFilePath != "" {
		if data, err := readTailFile(s.deps.Paths.LogFilePath, 2<<20); err == nil {
			addText("logs/ocpool.log", data)
		}
	} else if data, err := readTailFile("data/logs/ocpool.log", 2<<20); err == nil {
		addText("logs/ocpool.log", data)
	}
}

func readTailFile(path string, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := int64(0)
	if st.Size() > maxBytes {
		off = st.Size() - maxBytes
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", err
	}
	b, err := io.ReadAll(f)
	return string(b), err
}
