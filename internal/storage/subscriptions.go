package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"ocpool/internal/crypto"
)

// CreateSubscription создаёт подписку на прокси.
func (s *Store) CreateSubscription(ctx context.Context, name, url string, autoHours int) (*ProxySubscription, error) {
	if url == "" {
		return nil, errors.New("url подписки обязателен")
	}
	if autoHours <= 0 {
		autoHours = 24
	}
	enc, err := s.cipher.EncryptString(url)
	if err != nil {
		return nil, err
	}
	id := crypto.RandomID("sub_")
	_, err = s.writer.ExecContext(ctx, `
INSERT INTO proxy_subscriptions (id, name, url_enc, auto_update_hours)
VALUES (?,?,?,?)`, id, name, enc, autoHours)
	if err != nil {
		return nil, err
	}
	return s.GetSubscription(ctx, id)
}

// GetSubscription возвращает подписку.
func (s *Store) GetSubscription(ctx context.Context, id string) (*ProxySubscription, error) {
	var sub ProxySubscription
	var urlEnc []byte
	var last sql.NullTime
	err := s.reader.QueryRowContext(ctx, `
SELECT id, name, url_enc, auto_update_hours, last_updated_at, created_at
FROM proxy_subscriptions WHERE id=?`, id).Scan(
		&sub.ID, &sub.Name, &urlEnc, &sub.AutoUpdateHours, &last, &sub.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sub.LastUpdatedAt = ptrTime(last)
	if s.cipher != nil {
		if plain, derr := s.cipher.Decrypt(urlEnc); derr == nil {
			sub.URL = string(plain)
		}
	}
	return &sub, nil
}

// ListSubscriptions возвращает все подписки.
func (s *Store) ListSubscriptions(ctx context.Context) ([]*ProxySubscription, error) {
	rows, err := s.reader.QueryContext(ctx, `
SELECT id, name, url_enc, auto_update_hours, last_updated_at, created_at
FROM proxy_subscriptions ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ProxySubscription
	for rows.Next() {
		var sub ProxySubscription
		var urlEnc []byte
		var last sql.NullTime
		if err := rows.Scan(&sub.ID, &sub.Name, &urlEnc, &sub.AutoUpdateHours, &last, &sub.CreatedAt); err != nil {
			return nil, err
		}
		sub.LastUpdatedAt = ptrTime(last)
		if s.cipher != nil {
			if plain, derr := s.cipher.Decrypt(urlEnc); derr == nil {
				sub.URL = string(plain)
			}
		}
		out = append(out, &sub)
	}
	return out, rows.Err()
}

// MarkSubscriptionUpdated обновляет время последнего обновления.
func (s *Store) MarkSubscriptionUpdated(ctx context.Context, id string, at time.Time) error {
	_, err := s.writer.ExecContext(ctx,
		`UPDATE proxy_subscriptions SET last_updated_at=? WHERE id=?`, at, id)
	return err
}

// DeleteSubscription удаляет подписку.
func (s *Store) DeleteSubscription(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM proxy_subscriptions WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
