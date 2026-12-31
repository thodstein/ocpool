package storage

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// LogFilter — фильтр пагинированного журнала.
type LogFilter struct {
	PoolID    string
	AccountID string
	Limit     int
	Offset    int
	Since     *time.Time
	Until     *time.Time
	MinStatus int
}

const logColumns = `id, timestamp, pool_id, session_hash, account_id, account_label,
	proxy_id, external_ip, model, endpoint, http_status, retries, hedged,
	ttfb_ms, total_ms, prompt_tokens, completion_tokens, error_reason`

func scanLog(sc interface {
	Scan(dest ...any) error
}) (*RequestLog, error) {
	var l RequestLog
	var ts time.Time
	var sessionHash, accountID, accountLabel, proxyID, externalIP, model, endpoint, errReason sql.NullString
	var ttfb, total sql.NullInt64
	var hedged int
	err := sc.Scan(
		&l.ID, &ts, &l.PoolID, &sessionHash, &accountID, &accountLabel,
		&proxyID, &externalIP, &model, &endpoint, &l.HTTPStatus, &l.Retries,
		&hedged, &ttfb, &total, &l.PromptTokens, &l.CompletionTokens, &errReason,
	)
	if err != nil {
		return nil, err
	}
	l.Timestamp = ts.UTC()
	l.SessionHash = ptrString(sessionHash)
	l.AccountID = ptrString(accountID)
	l.AccountLabel = ptrString(accountLabel)
	l.ProxyID = ptrString(proxyID)
	l.ExternalIP = ptrString(externalIP)
	l.Model = ptrString(model)
	l.Endpoint = ptrString(endpoint)
	l.ErrorReason = ptrString(errReason)
	l.TTFBMs = ptrInt(ttfb)
	l.TotalMs = ptrInt(total)
	l.Hedged = hedged != 0
	return &l, nil
}

// InsertLog синхронно вставляет одну запись (используется тестами; горячий
// путь использует Recorder).
func (s *Store) InsertLog(ctx context.Context, l *RequestLog) (int64, error) {
	if l.Timestamp.IsZero() {
		l.Timestamp = time.Now().UTC()
	}
	res, err := s.writer.ExecContext(ctx, `
INSERT INTO request_logs (timestamp, pool_id, session_hash, account_id, account_label,
	proxy_id, external_ip, model, endpoint, http_status, retries, hedged,
	ttfb_ms, total_ms, prompt_tokens, completion_tokens, error_reason)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		l.Timestamp, l.PoolID, l.SessionHash, l.AccountID, l.AccountLabel,
		l.ProxyID, l.ExternalIP, l.Model, l.Endpoint, l.HTTPStatus, l.Retries,
		boolToInt(l.Hedged), l.TTFBMs, l.TotalMs, l.PromptTokens, l.CompletionTokens,
		l.ErrorReason)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListLogs возвращает страницу журнала с общим числом записей.
func (s *Store) ListLogs(ctx context.Context, f LogFilter) ([]*RequestLog, int64, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	var where []string
	var args []any
	if f.PoolID != "" {
		where = append(where, "pool_id = ?")
		args = append(args, f.PoolID)
	}
	if f.AccountID != "" {
		where = append(where, "account_id = ?")
		args = append(args, f.AccountID)
	}
	if f.Since != nil {
		where = append(where, "timestamp >= ?")
		t := f.Since.UTC()
		args = append(args, t)
	}
	if f.Until != nil {
		where = append(where, "timestamp <= ?")
		t := f.Until.UTC()
		args = append(args, t)
	}
	if f.MinStatus > 0 {
		where = append(where, "http_status >= ?")
		args = append(args, f.MinStatus)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}

	var total int64
	if err := s.reader.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM request_logs`+clause, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	q := `SELECT ` + logColumns + ` FROM request_logs` + clause +
		` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, f.Limit, f.Offset)
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*RequestLog
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, l)
	}
	return out, total, rows.Err()
}

// PruneLogs удаляет записи старше retentionDays (ТЗ: 14 дней).
func (s *Store) PruneLogs(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = 14
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays)
	res, err := s.writer.ExecContext(ctx,
		`DELETE FROM request_logs WHERE timestamp < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// LogStats — агрегаты журнала за период.
type LogStats struct {
	Requests24h   int64
	CurrentRPM    int
	MedianTTFB    float64
	AvgTTFB       float64
	Tokens24h     int64
	ErrorCount24h int64
}

// StatsSince вычисляет агрегаты с указанного момента.
func (s *Store) StatsSince(ctx context.Context, since time.Time) (LogStats, error) {
	since = since.UTC()
	var st LogStats
	row := s.reader.QueryRowContext(ctx, `
SELECT COUNT(*),
	COALESCE(AVG(ttfb_ms),0),
	COALESCE(SUM(prompt_tokens + completion_tokens),0),
	COALESCE(SUM(CASE WHEN http_status >= 400 THEN 1 ELSE 0 END),0)
FROM request_logs WHERE timestamp >= ?`, since)
	if err := row.Scan(&st.Requests24h, &st.AvgTTFB, &st.Tokens24h, &st.ErrorCount24h); err != nil {
		return st, err
	}
	// Медиана TTFB — через перцентильный подзапрос (SQLite не имеет MEDIAN).
	var median sql.NullFloat64
	err := s.reader.QueryRowContext(ctx, `
SELECT ttfb_ms FROM request_logs
WHERE timestamp >= ? AND ttfb_ms IS NOT NULL AND ttfb_ms > 0
ORDER BY ttfb_ms
LIMIT 1 OFFSET (
	SELECT COUNT(*)/2 FROM request_logs
	WHERE timestamp >= ? AND ttfb_ms IS NOT NULL AND ttfb_ms > 0
)`, since, since).Scan(&median)
	if err == nil && median.Valid {
		st.MedianTTFB = median.Float64
	}
	// Текущий RPM: число запросов за последние 60 секунд.
	if err := s.reader.QueryRowContext(ctx, `
SELECT COUNT(*) FROM request_logs WHERE timestamp >= ?`,
		time.Now().UTC().Add(-60*time.Second)).Scan(&st.CurrentRPM); err != nil {
		return st, err
	}
	return st, nil
}
