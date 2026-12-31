package api

import (
	"context"
	"net/http"
	"strings"

	"ocpool/internal/crypto"
	"ocpool/internal/storage"
)

// secretSettings — ключи, которые никогда не возвращаются в GET /settings.
var secretSettings = map[string]bool{
	storage.SettingGithubToken:     true,
	storage.SettingAdminPassword:   true,
	storage.SettingLocalProxyToken: true,
	storage.SettingSessionSalt:     true,
}

// defaultSettings — значения по умолчанию для UI.
var defaultSettings = map[string]string{
	storage.SettingLanguage:         "ru",
	storage.SettingTheme:            "dark",
	storage.SettingPort:             "18080",
	storage.SettingAutoPortFallback: "1",
	storage.SettingUseUTLS:          "0",
	storage.SettingNotifications:    "1",
	storage.SettingAutoStart:        "0",
	storage.SettingDualAuthPools:    "1",
	storage.SettingHedgeModels:      "",
	storage.SettingFirstRunDone:     "0",
	storage.SettingSingboxFlavor:    "official",
}

// writableSettings — ключи, разрешённые к изменению через API.
var writableSettings = map[string]bool{
	storage.SettingLanguage:         true,
	storage.SettingTheme:            true,
	storage.SettingPort:             true,
	storage.SettingAutoPortFallback: true,
	storage.SettingUseUTLS:          true,
	storage.SettingNotifications:    true,
	storage.SettingAutoStart:        true,
	storage.SettingDualAuthPools:    true,
	storage.SettingHedgeModels:      true,
	storage.SettingFirstRunDone:     true,
	storage.SettingSingboxFlavor:    true,
	storage.SettingSingboxPath:      true,
	storage.SettingAutoUpdateCore:   true,
	storage.SettingIPCheckOnStart:   true,
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	all, err := s.deps.Store.GetAllSettings(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	out := map[string]any{}
	for k, v := range defaultSettings {
		out[k] = v
	}
	for k, v := range all {
		if secretSettings[k] {
			continue
		}
		out[k] = v
	}
	// Признаки наличия секретов (без раскрытия значений).
	_, hasGH := all[storage.SettingGithubToken]
	_, hasAdmin := all[storage.SettingAdminPassword]
	token, _ := all[storage.SettingLocalProxyToken]
	out["github_token_set"] = hasGH
	out["admin_password_set"] = hasAdmin
	out["local_proxy_token_set"] = token != ""
	writeJSON(w, 200, out)
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := decodeLenient(r, &body); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	ctx := r.Context()
	updates := map[string]string{}

	for k, raw := range body {
		val := anyToString(raw)
		switch k {
		case "github_token":
			if strings.TrimSpace(val) == "" {
				continue // пустое значение не затирает сохранённый токен
			}
			enc, err := s.cipher().EncryptString(strings.TrimSpace(val))
			if err != nil {
				writeError(w, 500, err.Error())
				return
			}
			// Храним как hex-строку в settings (BLOB в KV-таблице).
			updates[storage.SettingGithubToken] = "enc:" + hexEncode(enc)
			continue
		case "admin_password":
			if strings.TrimSpace(val) == "" {
				continue
			}
			updates[storage.SettingAdminPassword] = crypto.HashSecret(val)
			continue
		case "github_token_set", "admin_password_set", "local_proxy_token_set", "version", "commit", "build_date":
			continue
		}
		if !writableSettings[k] {
			continue
		}
		updates[k] = val
	}
	if len(updates) == 0 {
		writeJSON(w, 200, map[string]any{"ok": true, "updated": 0})
		return
	}
	if err := s.deps.Store.SetSettings(ctx, updates); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	// Автозапуск применяется к реестру ОС.
	if v, ok := updates[storage.SettingAutoStart]; ok && s.deps.Autostart != nil {
		_ = s.deps.Autostart.SetEnabled(v == "1" || v == "true")
	}
	if s.deps.OnSettingsChanged != nil {
		s.deps.OnSettingsChanged(context.Background())
	}
	writeJSON(w, 200, map[string]any{"ok": true, "updated": len(updates)})
}

func anyToString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bool:
		if x {
			return "1"
		}
		return "0"
	case float64:
		if x == float64(int64(x)) {
			return itoa64(int64(x))
		}
		return trimFloat(x)
	case nil:
		return ""
	default:
		return ""
	}
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [20]byte
	pos := len(b)
	for v > 0 {
		pos--
		b[pos] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		pos--
		b[pos] = '-'
	}
	return string(b[pos:])
}

func trimFloat(v float64) string {
	// Простое форматирование без экспоненты для порогов.
	n := int64(v)
	if float64(n) == v {
		return itoa64(n)
	}
	// Оставляем дробную часть через strconv-подобный цикл.
	return itoa64(n) + "." + itoa64(int64(v*1000)-n*1000)
}

func hexEncode(b []byte) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[i*2] = hexdigits[c>>4]
		out[i*2+1] = hexdigits[c&0xf]
	}
	return string(out)
}

// GitHubToken расшифровывает сохранённый PAT (для модуля обновлений).
func (s *Server) GitHubToken(ctx context.Context) string {
	raw, _ := s.deps.Store.GetSetting(ctx, storage.SettingGithubToken, "")
	if strings.HasPrefix(raw, "enc:") {
		if blob, err := hexDecode(strings.TrimPrefix(raw, "enc:")); err == nil {
			if plain, err := s.cipher().Decrypt(blob); err == nil {
				return string(plain)
			}
		}
	}
	return ""
}

func hexDecode(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, errBadRequest
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		hi, err1 := hexVal(s[i*2])
		lo, err2 := hexVal(s[i*2+1])
		if err1 != nil || err2 != nil {
			return nil, errBadRequest
		}
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func hexVal(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, errBadRequest
}
