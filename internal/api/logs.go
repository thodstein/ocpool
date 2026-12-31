package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"ocpool/internal/storage"
)

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := storage.LogFilter{
		PoolID:    q.Get("pool_id"),
		AccountID: q.Get("account_id"),
		Limit:     queryInt(r, "limit", 100),
		Offset:    queryInt(r, "offset", 0),
	}
	if status := queryInt(r, "min_status", 0); status > 0 {
		f.MinStatus = status
	}
	logs, total, err := s.deps.Store.ListLogs(r.Context(), f)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if logs == nil {
		logs = []*storage.RequestLog{}
	}
	writeJSON(w, 200, map[string]any{"items": logs, "total": total})
}

// streamLogs — SSE Live Logs + события шины.
func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}

	// Приветственное событие.
	fmt.Fprint(w, "retry: 3000\n")
	fmt.Fprint(w, "data: {\"type\":\"hello\"}\n\n")
	flusher.Flush()

	sub := s.deps.Hub.Subscribe(512)
	defer sub.Close()

	// Heartbeat раз в 15 секунд.
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev, open := <-sub.C():
			if !open {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			// Безымянные события: фронт читает их через EventSource.onmessage
			// и маршрутизирует по полю type.
			fmt.Fprintf(w, "data: %s\n\n", b)
			flusher.Flush()
		}
	}
}
