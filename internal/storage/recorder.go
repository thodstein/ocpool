package storage

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Параметры асинхронного batch-writer (ТЗ раздел 6).
const (
	recorderBufferSize = 16384
	batchSize          = 50
	flushInterval      = 500 * time.Millisecond
	closeDrainTimeout  = 10 * time.Second
)

// RecordEvent — событие для асинхронной записи: журнал и/или счётчики.
type RecordEvent struct {
	Log      *RequestLog
	Counters *AccountCounters
}

// Recorder — неблокирующий кольцевой канал + выделенный writer.
// Все записи request_logs и инкременты accounts выполняются пачками
// в одной транзакции через единственное writer-соединение.
type Recorder struct {
	store  *Store
	ch     chan RecordEvent
	wg     sync.WaitGroup
	closed atomic.Bool

	dropped atomic.Int64
}

func newRecorder(s *Store) *Recorder {
	r := &Recorder{store: s, ch: make(chan RecordEvent, recorderBufferSize)}
	r.wg.Add(1)
	go r.loop()
	return r
}

// Recorder возвращает активный batch-writer хранилища.
func (s *Store) Recorder() *Recorder { return s.recorder }

// DroppedCount — число событий, отброшенных из-за переполнения буфера.
func (r *Recorder) DroppedCount() int64 { return r.dropped.Load() }

// Record неблокирующе отправляет событие на запись. Если буфер переполнен,
// событие отбрасывается с атомарным счётчиком (горячий путь не блокируется).
func (r *Recorder) Record(ev RecordEvent) {
	if r == nil || r.closed.Load() {
		return
	}
	if ev.Log != nil && ev.Log.Timestamp.IsZero() {
		ev.Log.Timestamp = time.Now().UTC()
	}
	select {
	case r.ch <- ev:
	default:
		r.dropped.Add(1)
	}
}

// RecordLog — короткий путь для одной записи журнала.
func (r *Recorder) RecordLog(l *RequestLog) { r.Record(RecordEvent{Log: l}) }

// loop — главный цикл batch-writer.
func (r *Recorder) loop() {
	defer r.wg.Done()
	batch := make([]RecordEvent, 0, batchSize)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()

	flush := func() {
		if len(batch) == 0 {
			return
		}
		r.flushBatch(batch)
		batch = batch[:0]
	}

	for {
		select {
		case ev, ok := <-r.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, ev)
			if len(batch) >= batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// flushBatch записывает пачку в одной транзакции.
func (r *Recorder) flushBatch(batch []RecordEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	tx, err := r.store.writer.BeginTx(ctx, nil)
	if err != nil {
		// Повторная попытка через прямые вызовы, чтобы не терять пачку молча.
		r.fallbackFlush(batch)
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	for _, ev := range batch {
		if ev.Log != nil {
			l := ev.Log
			if _, err := tx.ExecContext(ctx, `
INSERT INTO request_logs (timestamp, pool_id, session_hash, account_id, account_label,
	proxy_id, external_ip, model, endpoint, http_status, retries, hedged,
	ttfb_ms, total_ms, prompt_tokens, completion_tokens, error_reason)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				l.Timestamp, l.PoolID, l.SessionHash, l.AccountID, l.AccountLabel,
				l.ProxyID, l.ExternalIP, l.Model, l.Endpoint, l.HTTPStatus, l.Retries,
				boolToInt(l.Hedged), l.TTFBMs, l.TotalMs, l.PromptTokens, l.CompletionTokens,
				l.ErrorReason); err != nil {
				// Одна плохая строка не должна валить всю пачку.
				continue
			}
		}
		if ev.Counters != nil {
			c := ev.Counters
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
				continue
			}
		}
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		r.fallbackFlush(batch)
		return
	}
	committed = true
}

// fallbackFlush — последовательная запись пачки без общей транзакции.
func (r *Recorder) fallbackFlush(batch []RecordEvent) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, ev := range batch {
		if ev.Log != nil {
			_, _ = r.store.InsertLog(ctx, ev.Log)
		}
		if ev.Counters != nil {
			_ = r.store.ApplyCounterBatch(ctx, []AccountCounters{*ev.Counters})
		}
	}
}

// Close прекращает приём событий, дожидается сброса буфера и останавливает горутину.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	if !r.closed.CompareAndSwap(false, true) {
		return
	}
	close(r.ch)
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(closeDrainTimeout):
	}
}
