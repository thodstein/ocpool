package storage

import (
	"context"
	"encoding/json"
)

// Глобальные ключи настроек (таблица settings, KV).
const (
	SettingLocalProxyToken  = "local_proxy_token"
	SettingAdminPassword    = "admin_password_hash"
	SettingLanguage         = "language"
	SettingTheme            = "theme"
	SettingAutoPortFallback = "auto_port_fallback"
	SettingUseUTLS          = "use_utls_chrome"
	SettingNotifications    = "notifications_enabled"
	SettingAutoStart        = "autostart_enabled"
	SettingSingboxFlavor    = "singbox_core_flavor"
	SettingSingboxPath      = "singbox_binary_path"
	SettingSingboxVersion   = "singbox_pinned_version"
	SettingGithubToken      = "github_token_enc"
	SettingUpdateChannel    = "update_channel"
	SettingLastUpdateCheck  = "last_update_check"
	SettingSessionSalt      = "local_session_salt"
	SettingHedgeModels      = "hedge_models"
	SettingDualAuthPools    = "dual_auth_headers"
	SettingPort             = "listen_port"
	SettingFirstRunDone     = "first_run_done"
	SettingAutoUpdateCore   = "auto_update_core"
	SettingIPCheckOnStart   = "ip_check_on_start"
	// Google AI Studio (веб-сессия без API-ключа): cookies шифруются, модели — JSON.
	SettingAIStudioCookies = "aistudio_cookies_enc"
	SettingAIStudioModels  = "aistudio_models"
	// Выученные RPM-лимиты моделей источников пула-маршрутизатора:
	// JSON-объект «sourceID|model» → запросов в минуту (см. proxy/router_limit.go).
	SettingRouterModelRPM = "router_model_rpm"
)

// GetSetting возвращает значение настройки или def, если ключ отсутствует.
func (s *Store) GetSetting(ctx context.Context, key, def string) (string, error) {
	var v string
	err := s.reader.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if err != nil {
		if err.Error() == "sql: no rows in result set" {
			return def, nil
		}
		return def, err
	}
	return v, nil
}

// SetSetting сохраняет настройку (UPSERT).
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.writer.ExecContext(ctx, `
INSERT INTO settings(key, value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// GetAllSettings возвращает все настройки картой.
func (s *Store) GetAllSettings(ctx context.Context) (map[string]string, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetSettings сохраняет несколько настроек в одной транзакции.
func (s *Store) SetSettings(ctx context.Context, kv map[string]string) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for k, v := range kv {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO settings(key, value) VALUES(?,?)
ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetJSONSetting читает JSON-настройку в dst.
func (s *Store) GetJSONSetting(ctx context.Context, key string, dst any) error {
	raw, err := s.GetSetting(ctx, key, "")
	if err != nil || raw == "" {
		return err
	}
	return json.Unmarshal([]byte(raw), dst)
}

// SetJSONSetting сохраняет структуру как JSON-настройку.
func (s *Store) SetJSONSetting(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.SetSetting(ctx, key, string(b))
}
