package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"ocpool/internal/opencode"
	"ocpool/internal/storage"
)

// ---------------- Google AI Studio (веб-сессия без API-ключа) ----------------

func (s *Server) aiStudioStatus(w http.ResponseWriter, r *http.Request) {
	if s.deps.AIStudio == nil {
		writeError(w, http.StatusServiceUnavailable, "сервис AI Studio не инициализирован")
		return
	}
	writeJSON(w, http.StatusOK, s.deps.AIStudio.Status(r.Context()))
}

type aiStudioConnectReq struct {
	Input string `json:"input"`
}

// aiStudioConnect — POST /api/v1/aistudio/connect: принимает cURL/строку cookie,
// проверяет сессию через ListModels, сохраняет cookies (шифрованно), обновляет
// список моделей AI Studio, источник роутера и синхронизирует OpenCode.
func (s *Server) aiStudioConnect(w http.ResponseWriter, r *http.Request) {
	if s.deps.AIStudio == nil {
		writeError(w, http.StatusServiceUnavailable, "сервис AI Studio не инициализирован")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "не удалось прочитать тело запроса")
		return
	}
	raw := strings.TrimSpace(string(body))
	input := raw
	if strings.HasPrefix(raw, "{") {
		var req aiStudioConnectReq
		if json.Unmarshal(body, &req) == nil && strings.TrimSpace(req.Input) != "" {
			input = req.Input
		}
	}
	if input == "" {
		writeError(w, http.StatusBadRequest, "пустой ввод: вставьте cURL запроса AI Studio или строку cookie")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	st, cerr := s.deps.AIStudio.Connect(ctx, input)
	if cerr != nil {
		writeError(w, http.StatusBadRequest, cerr.Error())
		return
	}
	msg, syncErr := s.syncOpenCodeAfterAIStudio(r, ctx)
	resp := map[string]any{"status": st, "opencode_synced": syncErr == nil, "opencode_message": msg}
	writeJSON(w, http.StatusOK, resp)
}

// aiStudioRefresh — POST /api/v1/aistudio/refresh: перечитывает список моделей.
func (s *Server) aiStudioRefresh(w http.ResponseWriter, r *http.Request) {
	if s.deps.AIStudio == nil {
		writeError(w, http.StatusServiceUnavailable, "сервис AI Studio не инициализирован")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	st, err := s.deps.AIStudio.RefreshModels(ctx)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	msg, syncErr := s.syncOpenCodeAfterAIStudio(r, ctx)
	resp := map[string]any{"status": st, "opencode_synced": syncErr == nil, "opencode_message": msg}
	writeJSON(w, http.StatusOK, resp)
}

// aiStudioDisconnect — POST /api/v1/aistudio/disconnect: удаляет cookies и источник.
func (s *Server) aiStudioDisconnect(w http.ResponseWriter, r *http.Request) {
	if s.deps.AIStudio == nil {
		writeError(w, http.StatusServiceUnavailable, "сервис AI Studio не инициализирован")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st, err := s.deps.AIStudio.Disconnect(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	msg, syncErr := s.syncOpenCodeAfterAIStudio(r, ctx)
	resp := map[string]any{"status": st, "opencode_synced": syncErr == nil, "opencode_message": msg}
	writeJSON(w, http.StatusOK, resp)
}

// syncOpenCodeAfterAIStudio обновляет список моделей провайдера
// opencode-free-pool в конфиге OpenCode (если провайдер уже настроен).
func (s *Server) syncOpenCodeAfterAIStudio(r *http.Request, ctx context.Context) (string, error) {
	det, err := opencode.Detect(nil)
	if err != nil || det.RecommendedPath == "" {
		return "OpenCode не найден на этом компьютере", errors.New("opencode не найден")
	}
	path := det.RecommendedPath
	raw, rerr := os.ReadFile(path)
	if rerr != nil || !strings.Contains(string(raw), opencode.ProviderID) {
		return "провайдер opencode-free-pool ещё не настроен — синхронизируйте вручную на странице OpenCode", errors.New("провайдер не настроен")
	}
	pool, perr := s.deps.Store.GetDefaultPool(ctx)
	if perr != nil {
		return "пул по умолчанию не найден", perr
	}
	models, merr := s.fetchPoolModels(ctx, pool)
	if merr != nil {
		return "не удалось получить модели пула: " + merr.Error(), merr
	}
	token, _ := s.deps.Store.GetSetting(ctx, storage.SettingLocalProxyToken, "")
	canonical := "opencode-go"
	if pool.ID == "zen" {
		canonical = "opencode"
	}
	baseURL := s.publicBaseURL(r) + "/pool/" + pool.ID + "/v1"
	res, aerr := opencode.ApplyPatch(path, opencode.PatchOptions{
		BaseURL: baseURL, APIKey: token, Canonical: canonical, Models: models, SyncModels: true,
	})
	if aerr != nil {
		return "ошибка синхронизации OpenCode: " + aerr.Error(), aerr
	}
	if s.deps.OnOpenCodeSynced != nil {
		s.deps.OnOpenCodeSynced()
	}
	changed := "без изменений"
	if res != nil && res.Changed {
		changed = "обновлён"
	}
	return fmt.Sprintf("OpenCode %s: моделей %d", changed, len(models)), nil
}
