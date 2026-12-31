package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrNotFound — запись не найдена.
var ErrNotFound = errors.New("запись не найдена")

const poolColumns = `id, name, upstream_base_url, provider_id, strategy, sticky_ttl_sec,
	max_concurrent_per_key, max_wait_exhausted_sec, rpm_soft_limit_default,
	free_only, hedge_enabled, hedge_delay_ms, prewarm_connections, fallback_pool_id,
	is_default, enabled, created_at`

func scanPool(sc interface {
	Scan(dest ...any) error
}) (*Pool, error) {
	var p Pool
	var freeOnly, hedge, prewarm, isDefault, enabled int
	var fallback sql.NullString
	var created time.Time
	err := sc.Scan(
		&p.ID, &p.Name, &p.UpstreamBaseURL, &p.ProviderID, &p.Strategy,
		&p.StickyTTLsec, &p.MaxConcurrentPerKey, &p.MaxWaitExhaustedSec,
		&p.RPMSoftLimitDefault, &freeOnly, &hedge, &p.HedgeDelayMs, &prewarm,
		&fallback, &isDefault, &enabled, &created,
	)
	if err != nil {
		return nil, err
	}
	p.FreeOnly = intToBool(int64(freeOnly))
	p.HedgeEnabled = intToBool(int64(hedge))
	p.PrewarmConnections = intToBool(int64(prewarm))
	p.IsDefault = intToBool(int64(isDefault))
	p.Enabled = intToBool(int64(enabled))
	p.FallbackPoolID = ptrString(fallback)
	p.CreatedAt = created.UTC()
	return &p, nil
}

// ListPools возвращает все пулы, отсортированные по дате создания.
func (s *Store) ListPools(ctx context.Context) ([]*Pool, error) {
	rows, err := s.reader.QueryContext(ctx,
		`SELECT `+poolColumns+` FROM pools ORDER BY is_default DESC, created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pool
	for rows.Next() {
		p, err := scanPool(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPool возвращает пул по ID.
func (s *Store) GetPool(ctx context.Context, id string) (*Pool, error) {
	row := s.reader.QueryRowContext(ctx,
		`SELECT `+poolColumns+` FROM pools WHERE id = ?`, id)
	p, err := scanPool(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// GetDefaultPool возвращает пул с is_default=1.
func (s *Store) GetDefaultPool(ctx context.Context) (*Pool, error) {
	row := s.reader.QueryRowContext(ctx,
		`SELECT `+poolColumns+` FROM pools WHERE is_default = 1 AND enabled = 1 LIMIT 1`)
	p, err := scanPool(row)
	if errors.Is(err, sql.ErrNoRows) {
		// Фолбэк: любой включённый пул.
		row = s.reader.QueryRowContext(ctx,
			`SELECT `+poolColumns+` FROM pools WHERE enabled = 1 ORDER BY created_at LIMIT 1`)
		p, err = scanPool(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
	}
	return p, err
}

// CreatePool создаёт новый пул.
func (s *Store) CreatePool(ctx context.Context, p *Pool) error {
	if p.ID == "" {
		return errors.New("id пула обязателен")
	}
	if p.Strategy == "" {
		p.Strategy = StrategyBurstSticky
	}
	if p.StickyTTLsec == 0 {
		p.StickyTTLsec = 1800
	}
	if p.MaxConcurrentPerKey == 0 {
		p.MaxConcurrentPerKey = 1
	}
	if p.MaxWaitExhaustedSec == 0 {
		p.MaxWaitExhaustedSec = 15
	}
	if p.HedgeDelayMs == 0 {
		p.HedgeDelayMs = 4000
	}
	_, err := s.writer.ExecContext(ctx, `
INSERT INTO pools (id, name, upstream_base_url, provider_id, strategy, sticky_ttl_sec,
	max_concurrent_per_key, max_wait_exhausted_sec, rpm_soft_limit_default, free_only,
	hedge_enabled, hedge_delay_ms, prewarm_connections, fallback_pool_id,
	is_default, enabled, created_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Name, p.UpstreamBaseURL, p.ProviderID, p.Strategy, p.StickyTTLsec,
		p.MaxConcurrentPerKey, p.MaxWaitExhaustedSec, p.RPMSoftLimitDefault, boolToInt(p.FreeOnly),
		boolToInt(p.HedgeEnabled), p.HedgeDelayMs, boolToInt(p.PrewarmConnections),
		nullString(p.FallbackPoolID), boolToInt(p.IsDefault), boolToInt(p.Enabled),
		time.Now().UTC())
	if err != nil {
		return err
	}
	if p.IsDefault {
		return s.setDefaultPool(ctx, p.ID)
	}
	return nil
}

// setDefaultPool сбрасывает флаг default у остальных пулов.
func (s *Store) setDefaultPool(ctx context.Context, id string) error {
	if _, err := s.writer.ExecContext(ctx, `UPDATE pools SET is_default = 0`); err != nil {
		return err
	}
	_, err := s.writer.ExecContext(ctx, `UPDATE pools SET is_default = 1 WHERE id = ?`, id)
	return err
}

// SetDefaultPool делает пул пулом по умолчанию.
func (s *Store) SetDefaultPool(ctx context.Context, id string) error {
	if _, err := s.GetPool(ctx, id); err != nil {
		return err
	}
	return s.setDefaultPool(ctx, id)
}

// UpdatePool обновляет изменяемые поля пула.
func (s *Store) UpdatePool(ctx context.Context, p *Pool) error {
	res, err := s.writer.ExecContext(ctx, `
UPDATE pools SET name=?, upstream_base_url=?, provider_id=?, strategy=?, sticky_ttl_sec=?,
	max_concurrent_per_key=?, max_wait_exhausted_sec=?, rpm_soft_limit_default=?, free_only=?,
	hedge_enabled=?, hedge_delay_ms=?, prewarm_connections=?, fallback_pool_id=?,
	is_default=?, enabled=?
WHERE id=?`,
		p.Name, p.UpstreamBaseURL, p.ProviderID, p.Strategy, p.StickyTTLsec,
		p.MaxConcurrentPerKey, p.MaxWaitExhaustedSec, p.RPMSoftLimitDefault, boolToInt(p.FreeOnly),
		boolToInt(p.HedgeEnabled), p.HedgeDelayMs, boolToInt(p.PrewarmConnections),
		nullString(p.FallbackPoolID), boolToInt(p.IsDefault), boolToInt(p.Enabled), p.ID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	if p.IsDefault {
		return s.setDefaultPool(ctx, p.ID)
	}
	return nil
}

// DeletePool удаляет пул (аккаунты удаляются каскадно).
func (s *Store) DeletePool(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM pools WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
