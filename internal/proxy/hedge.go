package proxy

import (
	"bytes"
	"context"
	"net/http"
	"time"

	"ocpool/internal/rotator"
	"ocpool/internal/storage"
)

// runHedgeRound реализует «Турбо-дубль»:
//  1. основной запрос уходит на выбранный ключ;
//  2. если за hedgeDelay не получен готовый ответ — выбирается второй ключ
//     (по возможности с другим прокси/IP) и запускается копия;
//  3. первый валидный live-ответ побеждает, контекст проигравшего отменяется.
//
// Жизненный цикл проигравшего selection (release/report) обрабатывается здесь;
// за winner.sel отвечает вызывающий (commitLive освобождает inflight).
func (h *Handler) runHedgeRound(parent context.Context, _ *storage.Pool, meta requestMeta,
	incoming http.Header, body []byte, excluded map[string]bool) (*attemptResult, bool) {

	pool := meta.pool
	delay := h.hedgeDelay
	if pool.HedgeDelayMs > 0 {
		delay = time.Duration(pool.HedgeDelayMs) * time.Millisecond
	}

	sel1, err := h.engine.Select(parent, rotator.SelectRequest{
		PoolID: pool.ID, SessionKey: meta.rawSession, Exclude: excluded,
	})
	if err != nil {
		return nil, false
	}
	ctx1, cancel1 := context.WithCancel(parent)
	defer cancel1()
	ch1 := make(chan *attemptResult, 1)
	go func() {
		ch1 <- h.attemptOnce(ctx1, sel1, meta, incoming, bytes.NewReader(body), int64(len(body)))
	}()

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case r1 := <-ch1:
		// Основной ответил до срабатывания таймера — hedge не нужен.
		cancel1()
		return r1, true
	case <-timer.C:
		// Таймер вышел: запускаем дубль.
	case <-parent.Done():
		cancel1()
		h.engine.Release(sel1.Account.ID)
		return nil, true
	}

	ex2 := cloneExclude(excluded)
	ex2[sel1.Account.ID] = true
	sel2, err := h.engine.Select(parent, rotator.SelectRequest{
		PoolID: pool.ID, SessionKey: meta.rawSession, Exclude: ex2,
		PreferDifferentProxy: sel1.Account.ID,
	})
	if err != nil {
		// Второго ключа нет — просто ждём основной.
		r1 := <-ch1
		cancel1()
		return r1, true
	}

	ctx2, cancel2 := context.WithCancel(parent)
	defer cancel2()
	ch2 := make(chan *attemptResult, 1)
	go func() {
		ch2 <- h.attemptOnce(ctx2, sel2, meta, incoming, bytes.NewReader(body), int64(len(body)))
	}()

	var r1, r2 *attemptResult
	for r1 == nil || r2 == nil {
		select {
		case r1 = <-ch1:
			if r1 != nil && r1.live != nil {
				// Победа основного: отменяем дубль.
				cancel2()
				h.engine.Release(sel2.Account.ID)
				go drain(ch2)
				return r1, true
			}
		case r2 = <-ch2:
			if r2 != nil && r2.live != nil {
				// Победа дубля: отменяем основной.
				cancel1()
				h.engine.Release(sel1.Account.ID)
				go drain(ch1)
				h.metricsHedgeWin()
				return r2, true
			}
		case <-parent.Done():
			cancel1()
			cancel2()
			h.engine.Release(sel1.Account.ID)
			h.engine.Release(sel2.Account.ID)
			return nil, true
		}
	}

	// Оба завершились отказом: освобождаем и штрафуем второй; первый — вызывающему.
	cancel1()
	cancel2()
	if r2 != nil && r2.fail != nil {
		h.engine.ReportFailure(context.Background(), sel2.Account.ID, r2.fail.info)
	}
	h.engine.Release(sel2.Account.ID)
	return r1, true
}

func drain(ch <-chan *attemptResult) {
	for range ch {
	}
}

func cloneExclude(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (h *Handler) metricsHedgeWin() {
	h.engine.Metrics().HedgeWins.Add(1)
}
