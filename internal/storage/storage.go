// Package storage: открытие БД, миграции, пулы соединений и lifecycle.
package storage

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go драйвер SQLite (без CGO)

	"ocpool/internal/crypto"
)

// Store — фасад хранилища. Writer имеет ровно одно соединение и используется
// для всех записей (включая асинхронный batch-writer); reader — отдельный пул
// для чтения. Это полностью исключает SQLITE_BUSY под нагрузкой (ТЗ п.6).
type Store struct {
	writer *sql.DB
	reader *sql.DB
	cipher *crypto.Cipher
	path   string

	recorder *Recorder
}

// DSN строит file:-URI с пер-соединенческими прагмами.
func DSN(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	slashed := filepath.ToSlash(abs)
	if len(slashed) >= 2 && slashed[1] == ':' {
		slashed = "/" + slashed // /D:/... для file URI на Windows
	}
	u := &url.URL{Scheme: "file", Path: slashed}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	u.RawQuery = q.Encode()
	return u.String()
}

// Open открывает (при необходимости создаёт) БД и применяет миграции.
func Open(path string, cipher *crypto.Cipher) (*Store, error) {
	dsn := DSN(path)

	writer, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	writer.SetConnMaxLifetime(0)

	reader, err := sql.Open("sqlite", dsn)
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	reader.SetMaxOpenConns(8)
	reader.SetMaxIdleConns(4)
	reader.SetConnMaxLifetime(0)

	s := &Store{writer: writer, reader: reader, cipher: cipher, path: path}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.migrate(ctx); err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, fmt.Errorf("миграция БД: %w", err)
	}
	s.recorder = newRecorder(s)
	return s, nil
}

// Writer возвращает выделенный пул записи (для batch-writer и миграций).
func (s *Store) Writer() *sql.DB { return s.writer }

// Reader возвращает пул чтения.
func (s *Store) Reader() *sql.DB { return s.reader }

// Cipher возвращает шифровальщик хранилища.
func (s *Store) Cipher() *crypto.Cipher { return s.cipher }

// Path возвращает путь к файлу БД.
func (s *Store) Path() string { return s.path }

// migrate применяет схему. Все CREATE IF NOT EXISTS идемпотентны.
func (s *Store) migrate(ctx context.Context) error {
	stmts := schemaStatements()
	for _, stmt := range stmts {
		if _, err := s.writer.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("statement failed: %w\nSQL: %s", err, firstLine(stmt))
		}
	}
	// Колонки, добавленные после первого релиза: CREATE TABLE IF NOT EXISTS
	// не меняет уже существующие таблицы, поэтому докатываем их отдельно.
	if err := s.ensureColumn(ctx, "pools", "free_only", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("миграция pools.free_only: %w", err)
	}
	// Версия схемы для будущих миграций.
	var v int
	if err := s.writer.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&v); err == nil && v < 1 {
		_, _ = s.writer.ExecContext(ctx, `PRAGMA user_version = 1`)
	}
	return nil
}

// ensureColumn добавляет колонку в существующую таблицу, если её ещё нет.
// Имена table/column — только внутренние константы, не пользовательский ввод.
func (s *Store) ensureColumn(ctx context.Context, table, column, ddl string) error {
	rows, err := s.writer.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return err
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	if found {
		return nil
	}
	_, err = s.writer.ExecContext(ctx, `ALTER TABLE `+table+` ADD COLUMN `+column+` `+ddl)
	return err
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		return s[:i]
	}
	if len(s) > 120 {
		return s[:120]
	}
	return s
}

// Checkpoint выполняет PRAGMA wal_checkpoint(TRUNCATE) — обязательно перед
// самозаменой exe (ТЗ п.4.7).
func (s *Store) Checkpoint(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// Close корректно останавливает batch-writer, делает checkpoint и закрывает пулы.
func (s *Store) Close() error {
	if s.recorder != nil {
		s.recorder.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = s.Checkpoint(ctx)
	_ = s.writer.Close()
	return s.reader.Close()
}

// parseInt64 безопасно парсит строку (вспомогательное для сканов).
func parseInt64(v string) int64 {
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

// schemaStatements возвращает полный DDL из ТЗ раздел 6.
func schemaStatements() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS pools (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    upstream_base_url TEXT NOT NULL,
    provider_id TEXT NOT NULL,
    strategy TEXT NOT NULL DEFAULT 'burst_sticky',
    sticky_ttl_sec INTEGER NOT NULL DEFAULT 1800,
    max_concurrent_per_key INTEGER NOT NULL DEFAULT 1,
    max_wait_exhausted_sec INTEGER NOT NULL DEFAULT 15,
    rpm_soft_limit_default INTEGER NOT NULL DEFAULT 0,
    free_only INTEGER NOT NULL DEFAULT 0,
    hedge_enabled INTEGER NOT NULL DEFAULT 0,
    hedge_delay_ms INTEGER NOT NULL DEFAULT 4000,
    prewarm_connections INTEGER NOT NULL DEFAULT 1,
    fallback_pool_id TEXT,
    is_default INTEGER NOT NULL DEFAULT 0,
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
		`CREATE TABLE IF NOT EXISTS proxies (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL,
    uri_enc BLOB NOT NULL,
    local_port INTEGER,
    external_ip TEXT,
    country_code TEXT,
    latency_ms INTEGER,
    status TEXT NOT NULL DEFAULT 'UNKNOWN',
    subscription_id TEXT,
    last_checked_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
		`CREATE TABLE IF NOT EXISTS accounts (
    id TEXT PRIMARY KEY,
    pool_id TEXT NOT NULL REFERENCES pools(id) ON DELETE CASCADE,
    label TEXT NOT NULL,
    api_key_enc BLOB NOT NULL,
    api_key_mask TEXT NOT NULL,
    api_key_hash TEXT NOT NULL,
    proxy_id TEXT REFERENCES proxies(id) ON DELETE SET NULL,
    proxy_mode TEXT NOT NULL DEFAULT 'strict',
    weight INTEGER NOT NULL DEFAULT 1,
    rpm_soft_limit INTEGER NOT NULL DEFAULT 0,
    learned_rpm_limit INTEGER NOT NULL DEFAULT 0,
    ewma_ttfb_ms REAL NOT NULL DEFAULT 0,
    state TEXT NOT NULL DEFAULT 'ACTIVE',
    cooldown_until DATETIME,
    backoff_step INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    last_http_status INTEGER,
    total_requests INTEGER NOT NULL DEFAULT 0,
    success_requests INTEGER NOT NULL DEFAULT 0,
    failed_requests INTEGER NOT NULL DEFAULT 0,
    total_prompt_tokens INTEGER NOT NULL DEFAULT 0,
    total_completion_tokens INTEGER NOT NULL DEFAULT 0,
    last_used_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT uq_pool_key UNIQUE(pool_id, api_key_hash)
)`,
		`CREATE TABLE IF NOT EXISTS request_logs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    timestamp DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    pool_id TEXT NOT NULL,
    session_hash TEXT,
    account_id TEXT,
    account_label TEXT,
    proxy_id TEXT,
    external_ip TEXT,
    model TEXT,
    endpoint TEXT,
    http_status INTEGER NOT NULL,
    retries INTEGER NOT NULL DEFAULT 0,
    hedged INTEGER NOT NULL DEFAULT 0,
    ttfb_ms INTEGER,
    total_ms INTEGER,
    prompt_tokens INTEGER DEFAULT 0,
    completion_tokens INTEGER DEFAULT 0,
    error_reason TEXT
)`,
		`CREATE INDEX IF NOT EXISTS idx_logs_timestamp ON request_logs(timestamp DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_logs_account ON request_logs(account_id, timestamp DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_accounts_pool_state ON accounts(pool_id, state)`,
		`CREATE TABLE IF NOT EXISTS settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
)`,
		`CREATE TABLE IF NOT EXISTS proxy_subscriptions (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    url_enc BLOB NOT NULL,
    auto_update_hours INTEGER NOT NULL DEFAULT 24,
    last_updated_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
		`CREATE TABLE IF NOT EXISTS pool_sources (
    id TEXT PRIMARY KEY,
    pool_id TEXT NOT NULL REFERENCES pools(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    base_url TEXT NOT NULL,
    api_key_enc BLOB,
    api_key_mask TEXT NOT NULL DEFAULT '',
    proxy_id TEXT REFERENCES proxies(id) ON DELETE SET NULL,
    model_map TEXT NOT NULL DEFAULT '{}',
    priority INTEGER NOT NULL DEFAULT 100,
    enabled INTEGER NOT NULL DEFAULT 1,
    state TEXT NOT NULL DEFAULT 'ACTIVE',
    cooldown_until DATETIME,
    last_error TEXT,
    last_http_status INTEGER,
    total_requests INTEGER NOT NULL DEFAULT 0,
    success_requests INTEGER NOT NULL DEFAULT 0,
    failed_requests INTEGER NOT NULL DEFAULT 0,
    last_used_at DATETIME,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
		`CREATE INDEX IF NOT EXISTS idx_sources_pool ON pool_sources(pool_id, priority)`,
	}
}
