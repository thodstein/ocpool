// Package api — Control Plane OCPool: REST Admin API (/api/v1), SSE Live Logs,
// CSRF/loopback-защита и опциональная парольная авторизация.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"ocpool/internal/aistudio"
	"ocpool/internal/config"
	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/netstack"
	"ocpool/internal/opencode"
	"ocpool/internal/rotator"
	"ocpool/internal/singbox"
	"ocpool/internal/storage"
)

// UpdateService — контракт самообновления (реализуется internal/updater).
type UpdateService interface {
	Check(ctx context.Context) (*UpdateInfo, error)
	Apply(ctx context.Context, progress func(stage string, percent int, message string)) error
}

// UpdateInfo — информация о релизе для API.
type UpdateInfo struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseNotes    string `json:"release_notes"`
	PublishedAt     string `json:"published_at"`
	AssetName       string `json:"asset_name"`
}

// AutostartService — управление автозапуском (HKCU Run).
type AutostartService interface {
	Enabled() bool
	SetEnabled(bool) error
}

// Deps — зависимости API.
type Deps struct {
	Store     *storage.Store
	Engine    *rotator.Engine
	Hub       *events.Hub
	Net       *netstack.Manager
	Singbox   *singbox.Manager
	AIStudio  *aistudio.Service
	Paths     *config.Paths
	Log       *slog.Logger
	Version   string
	Updater   UpdateService
	Autostart AutostartService
	// OnOpenCodeSynced вызывается после успешного патча конфига OpenCode.
	OnOpenCodeSynced func()
	// OnSettingsChanged вызывается после изменения настроек (переприменение к компонентам).
	OnSettingsChanged func(ctx context.Context)
	// OnSourceReset вызывается после ручного сброса, изменения или удаления
	// источника пула-маршрутизатора — сбрасывает in-memory cooldown и выученные
	// RPM-лимиты его моделей.
	OnSourceReset func(id string)
}

// Server — HTTP-сервер Admin API.
type Server struct {
	deps      Deps
	log       *slog.Logger
	startedAt time.Time

	sessMu   sync.Mutex
	sessions map[string]time.Time
}

// New создаёт Server.
func New(d Deps) *Server {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Version == "" {
		d.Version = "v1.0.0-dev"
	}
	return &Server{deps: d, log: d.Log, startedAt: time.Now(), sessions: map[string]time.Time{}}
}

// Handler возвращает полностью собранный обработчик /api/v1.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.registerRoutes(mux)
	return s.recoverer(s.requestLogger(s.csrf(s.auth(mux))))
}

// ---------- middleware ----------

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic in api", "path", r.URL.Path, "recover", rec)
				writeError(w, http.StatusInternalServerError, "внутренняя ошибка сервера")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(rw, r)
		if strings.HasPrefix(r.URL.Path, "/api/") {
			s.log.Debug("api", "method", r.Method, "path", r.URL.Path, "status", rw.status, "ms", time.Since(start).Milliseconds())
		}
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// Flush пробрасывает http.Flusher — необходимо для SSE Live Logs и потоков прогресса.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap даёт доступ к исходному ResponseWriter (для http.ResponseController).
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// csrf проверяет Origin/Referer для небезопасных методов (loopback-only сервис).
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		origin := r.Header.Get("Origin")
		if origin == "" {
			origin = r.Referer()
		}
		if origin != "" && !isLoopbackOrigin(origin) {
			writeError(w, http.StatusForbidden, "CSRF: запрещённый Origin")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackOrigin(origin string) bool {
	u := strings.ToLower(origin)
	for _, host := range []string{"://127.0.0.1", "://localhost", "://[::1]"} {
		if strings.Contains(u, host) {
			return true
		}
	}
	return false
}

// auth проверяет опциональный пароль администратора.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/auth/login" {
			next.ServeHTTP(w, r)
			return
		}
		hash, _ := s.deps.Store.GetSetting(r.Context(), storage.SettingAdminPassword, "")
		if hash == "" {
			next.ServeHTTP(w, r)
			return
		}
		token := r.Header.Get("X-Admin-Token")
		if token == "" {
			if a := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); a != "" {
				token = a
			}
		}
		if token == "" {
			token = r.URL.Query().Get("token") // для EventSource
		}
		if !s.validSession(token) {
			writeError(w, http.StatusUnauthorized, "требуется пароль администратора")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) validSession(token string) bool {
	if token == "" {
		return false
	}
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	exp, ok := s.sessions[token]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(s.sessions, token)
		return false
	}
	s.sessions[token] = time.Now().Add(12 * time.Hour)
	return true
}

func (s *Server) issueSession() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	s.sessMu.Lock()
	s.sessions[tok] = time.Now().Add(12 * time.Hour)
	s.sessMu.Unlock()
	return tok
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"message": msg}})
}

// decodeLenient декодирует JSON, не падая на лишних полях фронтенда.
func decodeLenient(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(r.Body).Decode(dst)
}

func pathID(r *http.Request, name string) string {
	return r.PathValue(name)
}

func queryInt(r *http.Request, key string, def int) int {
	v := r.URL.Query().Get(key)
	if v == "" {
		return def
	}
	n := 0
	for _, c := range v {
		if c < '0' || c > '9' {
			return def
		}
		n = n*10 + int(c-'0')
	}
	return n
}

var errBadRequest = errors.New("bad request")

// ensureCrypto возвращает шифровальщик хранилища.
func (s *Server) cipher() *crypto.Cipher { return s.deps.Store.Cipher() }

// opencodeDetector — обёртка для тестируемости.
var opencodeDetect = opencode.Detect
