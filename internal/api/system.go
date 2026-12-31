package api

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// updateCheck — GET /api/v1/update/check.
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	if s.deps.Updater == nil {
		writeJSON(w, 200, &UpdateInfo{
			CurrentVersion: s.deps.Version,
			LatestVersion:  s.deps.Version,
		})
		return
	}
	info, err := s.deps.Updater.Check(r.Context())
	if err != nil {
		writeError(w, 502, "не удалось проверить обновления: "+err.Error())
		return
	}
	writeJSON(w, 200, info)
}

// updateApply — POST /api/v1/update/apply (SSE-прогресс скачивания и замены).
func (s *Server) updateApply(w http.ResponseWriter, r *http.Request) {
	if s.deps.Updater == nil {
		writeError(w, 503, "модуль обновлений недоступен")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)

	send := func(stage string, pct int, msg string) {
		b, _ := json.Marshal(map[string]any{"stage": stage, "percent": pct, "message": msg})
		fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}
	send("start", 0, "Проверка и скачивание обновления")
	if err := s.deps.Updater.Apply(r.Context(), send); err != nil {
		send("error", 0, err.Error())
		return
	}
	send("done", 100, "Обновление установлено, перезапуск…")
}
