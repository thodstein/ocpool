package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"ocpool/internal/crypto"
)

// ErrDuplicateKey — ключ уже существует в этом пуле (UNIQUE(pool_id, api_key_hash)).
var ErrDuplicateKey = errors.New("такой API-ключ уже добавлен в этот пул")

const accountColumns = `id, pool_id, label, api_key_enc, api_key_mask, api_key_hash,
	proxy_id, proxy_mode, weight, rpm_soft_limit, learned_rpm_limit, ewma_ttfb_ms,
	state, cooldown_until, backoff_step, last_error, last_http_status,
	total_requests, success_requests, failed_requests,
	total_prompt_tokens, total_completion_tokens, last_used_at, created_at`

func (s *Store) scanAccount(sc interface {
	Scan(dest ...any) error
}) (*Account, error) {
	var a Account
	var keyEnc []byte
	var proxyID, lastError sql.NullString
	var cooldown, lastUsed sql.NullTime
	var lastStatus sql.NullInt64
	var createdAt time.Time
	err := sc.Scan(
		&a.ID, &a.PoolID, &a.Label, &keyEnc, &a.APIKeyMask, &a.APIKeyHash,
		&proxyID, &a.ProxyMode, &a.Weight, &a.RPMSoftLimit, &a.LearnedRPMLimit,
		&a.EWMATTFBMs, &a.State, &cooldown, &a.BackoffStep, &lastError, &lastStatus,
		&a.TotalRequests, &a.SuccessRequests, &a.FailedRequests,
		&a.TotalPromptTokens, &a.TotalCompletionTok, &lastUsed, &createdAt,
	)
	if err != nil {
		return nil, err
	}
	a.ProxyID = ptrString(proxyID)
	a.LastError = ptrString(lastError)
	a.CooldownUntil = ptrTime(cooldown)
	a.LastUsedAt = ptrTime(lastUsed)
	if lastStatus.Valid {
		v := int(lastStatus.Int64)
		a.LastHTTPStatus = &v
	}
	a.CreatedAt = createdAt.UTC()
	// Сохраняем исходный blob: UpdateAccount перезаписывает api_key_enc и без него
	// падает NOT NULL constraint failed.
	a.APIKeyEnc = keyEnc
	if s.cipher != nil && len(keyEnc) > 0 {
		if plain, derr := s.cipher.Decrypt(keyEnc); derr == nil {
			a.APIKey = string(plain)
		}
	}
	return &a, nil
}

// IsDuplicateError распознаёт нарушение UNIQUE(pool_id, api_key_hash).
func IsDuplicateError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// AccountInput — данные для создания/обновления аккаунта.
type AccountInput struct {
	PoolID       string  `json:"pool_id"`
	Label        string  `json:"label"`
	APIKey       string  `json:"api_key"`
	ProxyID      *string `json:"proxy_id,omitempty"`
	ProxyMode    string  `json:"proxy_mode"`
	Weight       int     `json:"weight"`
	RPMSoftLimit int     `json:"rpm_soft_limit"`
}

// CreateAccount шифрует ключ и создаёт аккаунт. Один и тот же ключ можно
// добавить в разные пулы, но не дважды в один (составной UNIQUE).
func (s *Store) CreateAccount(ctx context.Context, in AccountInput) (*Account, error) {
	key := strings.TrimSpace(in.APIKey)
	if key == "" {
		return nil, errors.New("api_key обязателен")
	}
	if in.PoolID == "" {
		return nil, errors.New("pool_id обязателен")
	}
	if _, err := s.GetPool(ctx, in.PoolID); err != nil {
		return nil, err
	}
	enc, err := s.cipher.EncryptString(key)
	if err != nil {
		return nil, err
	}
	id := crypto.RandomID("acc_")
	mask := crypto.MaskSecret(key)
	hash := crypto.HashSecret(key)
	mode := in.ProxyMode
	if mode == "" {
		mode = "strict"
	}
	weight := in.Weight
	if weight <= 0 {
		weight = 1
	}
	_, err = s.writer.ExecContext(ctx, `
INSERT INTO accounts (id, pool_id, label, api_key_enc, api_key_mask, api_key_hash,
	proxy_id, proxy_mode, weight, rpm_soft_limit, state)
VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, in.PoolID, defaultLabel(in.Label, mask), enc, mask, hash,
		nullString(in.ProxyID), mode, weight, in.RPMSoftLimit, StateActive)
	if err != nil {
		if IsDuplicateError(err) {
			return nil, ErrDuplicateKey
		}
		return nil, err
	}
	return s.GetAccount(ctx, id)
}

func defaultLabel(label, mask string) string {
	if strings.TrimSpace(label) != "" {
		return strings.TrimSpace(label)
	}
	return "Ключ " + mask
}

// BulkAccountLine — строка массового импорта.
type BulkAccountLine struct {
	Label    string `json:"label"`
	Key      string `json:"key"`
	ProxyURI string `json:"proxy_uri,omitempty"`
}

// BulkCreateResult — результат массового импорта.
type BulkCreateResult struct {
	Created    int      `json:"created"`
	Skipped    int      `json:"skipped"`
	Errors     []string `json:"errors"`
	AccountIDs []string `json:"account_ids"`
}

// BulkCreateAccounts импортирует ключи построчно/CSV. Дубликаты пропускаются.
func (s *Store) BulkCreateAccounts(ctx context.Context, poolID string, lines []BulkAccountLine) (*BulkCreateResult, error) {
	res := &BulkCreateResult{}
	for i, ln := range lines {
		key := strings.TrimSpace(ln.Key)
		if key == "" {
			continue
		}
		in := AccountInput{PoolID: poolID, Label: ln.Label, APIKey: key}
		if strings.TrimSpace(ln.ProxyURI) != "" {
			pid, err := s.findOrCreateProxyByURI(ctx, ln.ProxyURI)
			if err != nil {
				res.Errors = append(res.Errors, err.Error())
			} else {
				in.ProxyID = &pid
			}
		}
		acc, err := s.CreateAccount(ctx, in)
		if err != nil {
			if errors.Is(err, ErrDuplicateKey) {
				res.Skipped++
				continue
			}
			res.Errors = append(res.Errors, formatLineErr(i, err))
			continue
		}
		res.Created++
		res.AccountIDs = append(res.AccountIDs, acc.ID)
	}
	return res, nil
}

func formatLineErr(i int, err error) string {
	return "строка " + itoa(i+1) + ": " + err.Error()
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b [20]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		b[pos] = '-'
	}
	return string(b[pos:])
}

// GetAccount возвращает аккаунт по ID с расшифрованным ключом.
func (s *Store) GetAccount(ctx context.Context, id string) (*Account, error) {
	row := s.reader.QueryRowContext(ctx,
		`SELECT `+accountColumns+` FROM accounts WHERE id=?`, id)
	a, err := s.scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// GetAccountByHash ищет аккаунт пула по hash ключа.
func (s *Store) GetAccountByHash(ctx context.Context, poolID, hash string) (*Account, error) {
	row := s.reader.QueryRowContext(ctx,
		`SELECT `+accountColumns+` FROM accounts WHERE pool_id=? AND api_key_hash=?`, poolID, hash)
	a, err := s.scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// ListAccounts возвращает аккаунты; poolID="" — все пулы.
func (s *Store) ListAccounts(ctx context.Context, poolID string) ([]*Account, error) {
	var rows *sql.Rows
	var err error
	if poolID == "" {
		rows, err = s.reader.QueryContext(ctx,
			`SELECT `+accountColumns+` FROM accounts ORDER BY pool_id, created_at`)
	} else {
		rows, err = s.reader.QueryContext(ctx,
			`SELECT `+accountColumns+` FROM accounts WHERE pool_id=? ORDER BY created_at`, poolID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Account
	for rows.Next() {
		a, err := s.scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListActiveForRotation возвращает аккаунты пула, способные участвовать
// в ротации (не DISABLED; остальные состояния фильтрует движок по времени).
func (s *Store) ListActiveForRotation(ctx context.Context, poolID string) ([]*Account, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT `+accountColumns+` FROM accounts
		 WHERE pool_id=? AND state != ? ORDER BY created_at`, poolID, StateDisabled)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Account
	for rows.Next() {
		a, err := s.scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAccountInput — изменяемые пользователем поля аккаунта.
type UpdateAccountInput struct {
	Label        *string `json:"label,omitempty"`
	APIKey       *string `json:"api_key,omitempty"`
	ProxyID      *string `json:"proxy_id,omitempty"`
	ProxyMode    *string `json:"proxy_mode,omitempty"`
	Weight       *int    `json:"weight,omitempty"`
	RPMSoftLimit *int    `json:"rpm_soft_limit,omitempty"`
	State        *string `json:"state,omitempty"`
}

// UpdateAccount обновляет аккаунт; API-ключ перешифровывается только при передаче.
func (s *Store) UpdateAccount(ctx context.Context, id string, in UpdateAccountInput) (*Account, error) {
	cur, err := s.GetAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	label := cur.Label
	if in.Label != nil {
		label = *in.Label
	}
	proxyID := cur.ProxyID
	if in.ProxyID != nil {
		if *in.ProxyID == "" {
			proxyID = nil
		} else {
			v := *in.ProxyID
			proxyID = &v
		}
	}
	mode := cur.ProxyMode
	if in.ProxyMode != nil && *in.ProxyMode != "" {
		mode = *in.ProxyMode
	}
	weight := cur.Weight
	if in.Weight != nil && *in.Weight > 0 {
		weight = *in.Weight
	}
	rpm := cur.RPMSoftLimit
	if in.RPMSoftLimit != nil {
		rpm = *in.RPMSoftLimit
	}
	state := cur.State
	if in.State != nil && *in.State != "" {
		state = *in.State
	}

	keyEnc := cur.APIKeyEnc
	mask := cur.APIKeyMask
	hash := cur.APIKeyHash
	if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
		key := strings.TrimSpace(*in.APIKey)
		enc, err := s.cipher.EncryptString(key)
		if err != nil {
			return nil, err
		}
		keyEnc = enc
		mask = crypto.MaskSecret(key)
		hash = crypto.HashSecret(key)
	}

	res, err := s.writer.ExecContext(ctx, `
UPDATE accounts SET label=?, api_key_enc=?, api_key_mask=?, api_key_hash=?,
	proxy_id=?, proxy_mode=?, weight=?, rpm_soft_limit=?, state=?
WHERE id=?`,
		label, keyEnc, mask, hash, nullString(proxyID), mode, weight, rpm, state, id)
	if err != nil {
		if IsDuplicateError(err) {
			return nil, ErrDuplicateKey
		}
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetAccount(ctx, id)
}

// DeleteAccount удаляет аккаунт.
func (s *Store) DeleteAccount(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM accounts WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAccountState обновляет состояние автомата и связанные поля.
func (s *Store) SetAccountState(ctx context.Context, id, state string, cooldownUntil *time.Time,
	backoffStep int, lastError string, httpStatus *int) error {
	var errText any
	if lastError == "" {
		errText = nil
	} else {
		errText = lastError
	}
	_, err := s.writer.ExecContext(ctx, `
UPDATE accounts SET state=?, cooldown_until=?, backoff_step=?, last_error=?, last_http_status=?
WHERE id=?`,
		state, nullTime(cooldownUntil), backoffStep, errText, nullInt64(httpStatus), id)
	return err
}

// ResetCooldown немедленно возвращает ключ в ACTIVE и сбрасывает backoff,
// а также автообученный лимит RPM (он мог быть снижен ошибочными 429).
func (s *Store) ResetCooldown(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `
UPDATE accounts SET state=?, cooldown_until=NULL, backoff_step=0,
	learned_rpm_limit=0, last_error=NULL, last_http_status=NULL WHERE id=?`, StateActive, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAccountMetrics обновляет EWMA TTFB и learned RPM (вызывается ротатором).
func (s *Store) SetAccountMetrics(ctx context.Context, id string, ewmaTTFB float64, learnedRPM int) error {
	_, err := s.writer.ExecContext(ctx, `
UPDATE accounts SET ewma_ttfb_ms=?, learned_rpm_limit=? WHERE id=?`, ewmaTTFB, learnedRPM, id)
	return err
}

// AccountCounters — пакетный прирост счётчиков аккаунта.
type AccountCounters struct {
	AccountID        string
	Total            int64
	Success          int64
	Failed           int64
	PromptTokens     int64
	CompletionTokens int64
	LastUsed         *time.Time
}

// ApplyCounterBatch атомарно применяет пачку счётчиков (batch-writer).
func (s *Store) ApplyCounterBatch(ctx context.Context, batch []AccountCounters) error {
	if len(batch) == 0 {
		return nil
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range batch {
		var lastUsed any
		if c.LastUsed != nil {
			lastUsed = *c.LastUsed
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE accounts SET
	total_requests = total_requests + ?,
	success_requests = success_requests + ?,
	failed_requests = failed_requests + ?,
	total_prompt_tokens = total_prompt_tokens + ?,
	total_completion_tokens = total_completion_tokens + ?,
	last_used_at = COALESCE(?, last_used_at)
WHERE id=?`,
			c.Total, c.Success, c.Failed, c.PromptTokens, c.CompletionTokens,
			lastUsed, c.AccountID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CountAccountsByState возвращает число аккаунтов пула в каждом состоянии.
func (s *Store) CountAccountsByState(ctx context.Context, poolID string) (map[string]int, error) {
	q := `SELECT state, COUNT(*) FROM accounts`
	args := []any{}
	if poolID != "" {
		q += ` WHERE pool_id=?`
		args = append(args, poolID)
	}
	q += ` GROUP BY state`
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}
