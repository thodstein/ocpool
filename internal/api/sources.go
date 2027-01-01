package api

import (
	"net/http"

	"ocpool/internal/storage"
)

// ---------------- Источники пула-маршрутизатора ----------------

func (s *Server) listSources(w http.ResponseWriter, r *http.Request) {
	poolID := pathID(r, "id")
	if _, err := s.deps.Store.GetPool(r.Context(), poolID); err != nil {
		writeError(w, 404, "пул не найден")
		return
	}
	srcs, err := s.deps.Store.ListSources(r.Context(), poolID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if srcs == nil {
		srcs = []*storage.Source{}
	}
	writeJSON(w, 200, srcs)
}

func (s *Server) createSource(w http.ResponseWriter, r *http.Request) {
	poolID := pathID(r, "id")
	var in storage.SourceInput
	if err := decodeLenient(r, &in); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	src, err := s.deps.Store.CreateSource(r.Context(), poolID, in)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, 201, src)
}

func (s *Server) updateSource(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	var in storage.UpdateSourceInput
	if err := decodeLenient(r, &in); err != nil {
		writeError(w, 400, "некорректный JSON")
		return
	}
	src, err := s.deps.Store.UpdateSource(r.Context(), id, in)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.notifySourceReset(id)
	writeJSON(w, 200, src)
}

func (s *Server) deleteSource(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	if err := s.deps.Store.DeleteSource(r.Context(), id); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.notifySourceReset(id)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) resetSource(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "id")
	if err := s.deps.Store.ResetSource(r.Context(), id); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	s.notifySourceReset(id)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// notifySourceReset сообщает data plane, что in-memory состояние источника
// (cooldown моделей, выученные лимиты) нужно сбросить после ручного действия.
func (s *Server) notifySourceReset(id string) {
	if s.deps.OnSourceReset != nil {
		s.deps.OnSourceReset(id)
	}
}
