package api

import "net/http"

// registerRoutes регистрирует все маршруты Admin API.
func (s *Server) registerRoutes(mux *http.ServeMux) {
	const p = "/api/v1"

	// Служебное / дашборд / версия / авторизация.
	mux.HandleFunc("GET "+p+"/version", s.handleVersion)
	mux.HandleFunc("POST "+p+"/auth/login", s.handleLogin)
	mux.HandleFunc("GET "+p+"/dashboard", s.handleDashboard)

	// Пулы.
	mux.HandleFunc("GET "+p+"/pools", s.listPools)
	mux.HandleFunc("POST "+p+"/pools", s.createPool)
	mux.HandleFunc("GET "+p+"/pools/{id}", s.getPool)
	mux.HandleFunc("PUT "+p+"/pools/{id}", s.updatePool)
	mux.HandleFunc("DELETE "+p+"/pools/{id}", s.deletePool)
	mux.HandleFunc("POST "+p+"/pools/{id}/default", s.setDefaultPool)

	// Источники пула-маршрутизатора (мульти-роутер с автоматическим переключением).
	mux.HandleFunc("GET "+p+"/pools/{id}/sources", s.listSources)
	mux.HandleFunc("POST "+p+"/pools/{id}/sources", s.createSource)
	mux.HandleFunc("PUT "+p+"/sources/{id}", s.updateSource)
	mux.HandleFunc("DELETE "+p+"/sources/{id}", s.deleteSource)
	mux.HandleFunc("POST "+p+"/sources/{id}/reset", s.resetSource)

	// Аккаунты.
	mux.HandleFunc("GET "+p+"/accounts", s.listAccounts)
	mux.HandleFunc("POST "+p+"/accounts", s.createAccount)
	mux.HandleFunc("POST "+p+"/accounts/bulk", s.bulkAccounts)
	mux.HandleFunc("POST "+p+"/accounts/{id}/test", s.testAccount)
	mux.HandleFunc("POST "+p+"/accounts/{id}/reset-cooldown", s.resetCooldown)
	mux.HandleFunc("GET "+p+"/accounts/{id}", s.getAccount)
	mux.HandleFunc("PUT "+p+"/accounts/{id}", s.updateAccount)
	mux.HandleFunc("DELETE "+p+"/accounts/{id}", s.deleteAccount)

	// Прокси.
	mux.HandleFunc("GET "+p+"/proxies", s.listProxies)
	mux.HandleFunc("POST "+p+"/proxies", s.createProxy)
	mux.HandleFunc("POST "+p+"/proxies/bulk", s.bulkProxies)
	mux.HandleFunc("POST "+p+"/proxies/test-all", s.testAllProxies)
	mux.HandleFunc("GET "+p+"/proxies/{id}", s.getProxy)
	mux.HandleFunc("PUT "+p+"/proxies/{id}", s.updateProxy)
	mux.HandleFunc("DELETE "+p+"/proxies/{id}", s.deleteProxy)

	// sing-box.
	mux.HandleFunc("GET "+p+"/singbox/status", s.singboxStatus)
	mux.HandleFunc("POST "+p+"/singbox/install", s.singboxInstall)
	mux.HandleFunc("POST "+p+"/singbox/restart", s.singboxRestart)
	mux.HandleFunc("POST "+p+"/singbox/start", s.singboxStart)
	mux.HandleFunc("POST "+p+"/singbox/stop", s.singboxStop)

	// Интеграция OpenCode.
	mux.HandleFunc("GET "+p+"/opencode/detect", s.opencodeDetect)
	mux.HandleFunc("GET "+p+"/opencode/backups", s.opencodeBackups)
	mux.HandleFunc("GET "+p+"/opencode/drift", s.opencodeDrift)
	mux.HandleFunc("POST "+p+"/opencode/sync", s.opencodeSync)
	mux.HandleFunc("POST "+p+"/opencode/rollback", s.opencodeRollback)

	// AI Studio (встроенный чат с моделями пула по умолчанию).
	mux.HandleFunc("GET "+p+"/playground/models", s.playgroundModels)
	mux.HandleFunc("POST "+p+"/playground/chat", s.playgroundChat)

	// Google AI Studio (веб-сессия без API-ключа): подключение cookies и модели.
	mux.HandleFunc("GET "+p+"/aistudio/status", s.aiStudioStatus)
	mux.HandleFunc("POST "+p+"/aistudio/connect", s.aiStudioConnect)
	mux.HandleFunc("POST "+p+"/aistudio/refresh", s.aiStudioRefresh)
	mux.HandleFunc("POST "+p+"/aistudio/disconnect", s.aiStudioDisconnect)

	// Логи и SSE.
	mux.HandleFunc("GET "+p+"/logs", s.listLogs)
	mux.HandleFunc("GET "+p+"/logs/stream", s.streamLogs)

	// Настройки.
	mux.HandleFunc("GET "+p+"/settings", s.getSettings)
	mux.HandleFunc("PUT "+p+"/settings", s.putSettings)

	// Бэкап / диагностика.
	mux.HandleFunc("POST "+p+"/backup/export", s.backupExport)
	mux.HandleFunc("POST "+p+"/backup/import", s.backupImport)
	mux.HandleFunc("GET "+p+"/diagnostics/bundle", s.diagnosticsBundle)

	// Обновления.
	mux.HandleFunc("GET "+p+"/update/check", s.updateCheck)
	mux.HandleFunc("POST "+p+"/update/apply", s.updateApply)
}
