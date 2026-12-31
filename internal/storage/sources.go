package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"ocpool/internal/crypto"
)

// Source — внешний источник пула-маршрутизатора: OpenAI-совместимый
// роутер/провайдер (например, OpenCode Go inference, ElysiumAI и т.п.)
// со своим ключом и картой моделей «модель клиента → модель источника».
// Пул, у которого есть источники, работает в режиме маршрутизатора:
// запросы обслуживаются по источникам с автоматическим переключением.
type Source struct {
	ID              string            `json:"id"`
	PoolID          string            `json:"pool_id"`
	Name            string            `json:"name"`
	BaseURL         string            `json:"base_url"`
	APIKeyEnc       []byte            `json:"-"`
	APIKey          string            `json:"-"` // только в памяти; никогда не сериализуется
	APIKeyMask      string            `json:"api_key_mask"`
	ProxyID         *string           `json:"proxy_id,omitempty"`
	ModelMap        map[string]string `json:"model_map"`
	Priority        int               `json:"priority"`
	Enabled         bool              `json:"enabled"`
	State           string            `json:"state"`
	CooldownUntil   *time.Time        `json:"cooldown_until,omitempty"`
	LastError       *string           `json:"last_error,omitempty"`
	LastHTTPStatus  *int              `json:"last_http_status,omitempty"`
	TotalRequests   int64             `json:"total_requests"`
	SuccessRequests int64             `json:"success_requests"`
	FailedRequests  int64             `json:"failed_requests"`
	LastUsedAt      *time.Time        `json:"last_used_at,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
}

// SourceInput — данные для создания источника.
type SourceInput struct {
	Name     string            `json:"name"`
	BaseURL  string            `json:"base_url"`
	APIKey   string            `json:"api_key"`
	ProxyID  *string           `json:"proxy_id,omitempty"`
	ModelMap map[string]string `json:"model_map"`
	Priority *int              `json:"priority,omitempty"`
	Enabled  *bool             `json:"enabled,omitempty"`
}

// UpdateSourceInput — изменяемые поля источника (частичное обновление).
type UpdateSourceInput struct {
	Name     *string            `json:"name,omitempty"`
	BaseURL  *string            `json:"base_url,omitempty"`
	APIKey   *string            `json:"api_key,omitempty"`
	ProxyID  *string            `json:"proxy_id,omitempty"`
	ModelMap *map[string]string `json:"model_map,omitempty"`
	Priority *int               `json:"priority,omitempty"`
	Enabled  *bool              `json:"enabled,omitempty"`
}

const sourceColumns = `id, pool_id, name, base_url, api_key_enc, api_key_mask, proxy_id, model_map,
	priority, enabled, state, cooldown_until, last_error, last_http_status,
	total_requests, success_requests, failed_requests, last_used_at, created_at`

func scanSource(sc interface {
	Scan(dest ...any) error
}, cipher *crypto.Cipher) (*Source, error) {
	var s Source
	var keyEnc []byte
	var modelMap string
	var enabled int
	var proxyID sql.NullString
	var cooldown, lastUsed sql.NullTime
	var lastErr sql.NullString
	var lastStatus sql.NullInt64
	var created time.Time
	err := sc.Scan(
		&s.ID, &s.PoolID, &s.Name, &s.BaseURL, &keyEnc, &s.APIKeyMask, &proxyID, &modelMap,
		&s.Priority, &enabled, &s.State, &cooldown, &lastErr, &lastStatus,
		&s.TotalRequests, &s.SuccessRequests, &s.FailedRequests, &lastUsed, &created,
	)
	if err != nil {
		return nil, err
	}
	s.APIKeyEnc = keyEnc // сохраняем blob: UpdateSource не должен терять ключ
	s.ProxyID = ptrString(proxyID)
	s.Enabled = intToBool(int64(enabled))
	s.CooldownUntil = ptrTime(cooldown)
	s.LastError = ptrString(lastErr)
	s.LastHTTPStatus = ptrInt(lastStatus)
	s.LastUsedAt = ptrTime(lastUsed)
	s.CreatedAt = created.UTC()
	s.ModelMap = map[string]string{}
	if strings.TrimSpace(modelMap) != "" {
		_ = json.Unmarshal([]byte(modelMap), &s.ModelMap)
	}
	if s.ModelMap == nil {
		s.ModelMap = map[string]string{}
	}
	if cipher != nil && len(keyEnc) > 0 {
		if plain, derr := cipher.DecryptString(keyEnc); derr == nil {
			s.APIKey = plain
		}
	}
	return &s, nil
}

func normalizeBaseURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return "", errors.New("base_url обязателен")
	}
	parsed, err := url.Parse(u)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("некорректный base_url: %q", raw)
	}
	return strings.TrimRight(u, "/"), nil
}

func validateModelMap(m map[string]string) (map[string]string, error) {
	if len(m) == 0 {
		return nil, errors.New("model_map обязателен: укажите хотя бы одну модель")
	}
	out := make(map[string]string, len(m))
	for clientModel, upstreamModel := range m {
		cm := strings.TrimSpace(clientModel)
		um := strings.TrimSpace(upstreamModel)
		if cm == "" || um == "" {
			return nil, errors.New("model_map: пустые имена моделей не допускаются")
		}
		out[cm] = um
	}
	return out, nil
}

// ListSources возвращает источники пула (по приоритету, затем по дате создания).
func (s *Store) ListSources(ctx context.Context, poolID string) ([]*Source, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT `+sourceColumns+` FROM pool_sources WHERE pool_id=? ORDER BY priority ASC, created_at ASC, id ASC`, poolID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Source
	for rows.Next() {
		src, err := scanSource(rows, s.cipher)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// GetSource возвращает источник по ID.
func (s *Store) GetSource(ctx context.Context, id string) (*Source, error) {
	row := s.reader.QueryRowContext(ctx, `SELECT `+sourceColumns+` FROM pool_sources WHERE id=?`, id)
	src, err := scanSource(row, s.cipher)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return src, err
}

// CreateSource создаёт источник в пуле.
func (s *Store) CreateSource(ctx context.Context, poolID string, in SourceInput) (*Source, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, errors.New("name источника обязателен")
	}
	baseURL, err := normalizeBaseURL(in.BaseURL)
	if err != nil {
		return nil, err
	}
	modelMap, err := validateModelMap(in.ModelMap)
	if err != nil {
		return nil, err
	}
	if _, err := s.GetPool(ctx, poolID); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, errors.New("пул не найден")
		}
		return nil, err
	}
	var proxyID *string
	if in.ProxyID != nil && strings.TrimSpace(*in.ProxyID) != "" {
		pid := strings.TrimSpace(*in.ProxyID)
		if _, perr := s.GetProxy(ctx, pid); perr != nil {
			return nil, errors.New("прокси не найден")
		}
		proxyID = &pid
	}
	var keyEnc []byte
	mask := ""
	if key := strings.TrimSpace(in.APIKey); key != "" {
		enc, eerr := s.cipher.EncryptString(key)
		if eerr != nil {
			return nil, eerr
		}
		keyEnc = enc
		mask = crypto.MaskSecret(key)
	}
	rawMap, _ := json.Marshal(modelMap)
	priority := 100
	if in.Priority != nil {
		priority = *in.Priority
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	id := crypto.RandomID("src_")
	_, err = s.writer.ExecContext(ctx, `
INSERT INTO pool_sources (id, pool_id, name, base_url, api_key_enc, api_key_mask, proxy_id, model_map,
	priority, enabled, state, created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, poolID, name, baseURL, keyEnc, mask, nullString(proxyID), string(rawMap), priority, boolToInt(enabled), StateActive, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return s.GetSource(ctx, id)
}

// UpdateSource обновляет источник; ключ перешифровывается только при передаче.
func (s *Store) UpdateSource(ctx context.Context, id string, in UpdateSourceInput) (*Source, error) {
	cur, err := s.GetSource(ctx, id)
	if err != nil {
		return nil, err
	}
	name := cur.Name
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
		name = strings.TrimSpace(*in.Name)
	}
	baseURL := cur.BaseURL
	if in.BaseURL != nil && strings.TrimSpace(*in.BaseURL) != "" {
		nb, nerr := normalizeBaseURL(*in.BaseURL)
		if nerr != nil {
			return nil, nerr
		}
		baseURL = nb
	}
	modelMap := cur.ModelMap
	if in.ModelMap != nil {
		nm, nerr := validateModelMap(*in.ModelMap)
		if nerr != nil {
			return nil, nerr
		}
		modelMap = nm
	}
	proxyID := cur.ProxyID
	if in.ProxyID != nil {
		if strings.TrimSpace(*in.ProxyID) == "" {
			proxyID = nil
		} else {
			pid := strings.TrimSpace(*in.ProxyID)
			if _, perr := s.GetProxy(ctx, pid); perr != nil {
				return nil, errors.New("прокси не найден")
			}
			proxyID = &pid
		}
	}
	priority := cur.Priority
	if in.Priority != nil {
		priority = *in.Priority
	}
	enabled := cur.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	keyEnc := cur.APIKeyEnc
	mask := cur.APIKeyMask
	if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
		key := strings.TrimSpace(*in.APIKey)
		enc, eerr := s.cipher.EncryptString(key)
		if eerr != nil {
			return nil, eerr
		}
		keyEnc = enc
		mask = crypto.MaskSecret(key)
	}
	rawMap, _ := json.Marshal(modelMap)
	_, err = s.writer.ExecContext(ctx, `
UPDATE pool_sources SET name=?, base_url=?, api_key_enc=?, api_key_mask=?, proxy_id=?, model_map=?,
	priority=?, enabled=?
WHERE id=?`,
		name, baseURL, keyEnc, mask, nullString(proxyID), string(rawMap), priority, boolToInt(enabled), id)
	if err != nil {
		return nil, err
	}
	return s.GetSource(ctx, id)
}

// DeleteSource удаляет источник.
func (s *Store) DeleteSource(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM pool_sources WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RecordSourceSuccess фиксирует успешный ответ источника: сбрасывает cooldown
// и ошибку, инкрементирует счётчики.
func (s *Store) RecordSourceSuccess(ctx context.Context, id string) error {
	now := time.Now().UTC()
	_, err := s.writer.ExecContext(ctx, `
UPDATE pool_sources SET state=?, cooldown_until=NULL, last_error=NULL, last_http_status=NULL,
	total_requests=total_requests+1, success_requests=success_requests+1, last_used_at=?
WHERE id=?`, StateActive, now, id)
	return err
}

// RecordSourceFailure переводит источник в состояние cooldown и фиксирует ошибку.
func (s *Store) RecordSourceFailure(ctx context.Context, id, state string, until *time.Time, errMsg string, status int) error {
	var errVal any
	if errMsg != "" {
		errVal = errMsg
	}
	var stVal any
	if status > 0 {
		stVal = status
	}
	_, err := s.writer.ExecContext(ctx, `
UPDATE pool_sources SET state=?, cooldown_until=?, last_error=?, last_http_status=?,
	total_requests=total_requests+1, failed_requests=failed_requests+1, last_used_at=?
WHERE id=?`, state, nullTime(until), errVal, stVal, time.Now().UTC(), id)
	return err
}

// ResetSource возвращает источник в ACTIVE и снимает cooldown (ручной сброс).
func (s *Store) ResetSource(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `
UPDATE pool_sources SET state=?, cooldown_until=NULL, last_error=NULL, last_http_status=NULL WHERE id=?`,
		StateActive, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
