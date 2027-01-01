// OCPool — автономный локальный ротатор аккаунтов, ускоритель RPM/TTFB
// и прокси-оркестратор для OpenCode.
//
// Точка входа: разбор флагов, Single Instance Mutex, сборка всех сервисов,
// Port Conflict Guard, фоновые циклы (автообновление, дрейф моделей, подписки,
// pre-warm, pruning логов, wake-recovery), системный трей Windows.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"

	"ocpool/internal/aistudio"
	"ocpool/internal/api"
	"ocpool/internal/autostart"
	"ocpool/internal/config"
	"ocpool/internal/crypto"
	"ocpool/internal/events"
	"ocpool/internal/instance"
	"ocpool/internal/netstack"
	"ocpool/internal/opencode"
	"ocpool/internal/power"
	"ocpool/internal/proxy"
	"ocpool/internal/rotator"
	"ocpool/internal/singbox"
	"ocpool/internal/storage"
	"ocpool/internal/toast"
	"ocpool/internal/tray"
	"ocpool/internal/updater"
	"ocpool/internal/version"
	"ocpool/internal/web"
)

// CLI-флаги.
var (
	flagVersion    = flag.Bool("version", false, "показать версию и выйти")
	flagConsole    = flag.Bool("console", false, "открыть консоль для отладочного вывода")
	flagMinimized  = flag.Bool("minimized", false, "запуск в трее без открытия браузера")
	flagPortable   = flag.Bool("portable", false, "портативный режим (данные рядом с exe)")
	flagCleanupOld = flag.Bool("cleanup-old", false, "удалить ocpool.exe.old после самообновления")
	flagDataDir    = flag.String("data-dir", "", "переопределить каталог данных")
	flagPort       = flag.Int("port", 0, "переопределить порт Web UI/прокси")
)

type appOptions struct {
	minimized bool
	port      int
}

// App — контейнер всех сервисов OCPool.
type App struct {
	paths *config.Paths
	log   *slog.Logger
	opts  appOptions

	cipher *crypto.Cipher
	store  *storage.Store
	hub    *events.Hub
	engine *rotator.Engine
	net    *netstack.Manager
	sb     *singbox.Manager

	proxyH     *proxy.Handler
	apiSrv     *api.Server
	apiHandler http.Handler
	webHandler http.Handler
	aiStudio   *aistudio.Service

	updaterSvc *updater.Service
	lock       *instance.Lock

	httpSrv *http.Server
	port    int

	ctx    context.Context
	cancel context.CancelFunc

	shutdownOnce sync.Once

	updateMu        sync.Mutex
	lastNotifiedVer string
}

func main() {
	flag.Parse()
	if *flagVersion {
		fmt.Println(version.String())
		return
	}
	if *flagCleanupOld {
		updater.CleanupOld()
	}

	// Консольный вывод для отладки (--console или запуск console-сборки из терминала).
	consoleOut := detectConsole(*flagConsole)

	paths, err := config.DefaultPaths(config.Options{
		PortableFlag:    *flagPortable,
		DataDirOverride: *flagDataDir,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "OCPool: не удалось определить каталоги:", err)
		os.Exit(1)
	}
	log := setupLogger(paths, consoleOut)
	slog.SetDefault(log)

	// Single Instance Named Mutex: повторный запуск открывает Web UI и выходит.
	lock, acquired, err := instance.Acquire(instance.MutexName)
	if err != nil {
		log.Warn("single instance mutex", "err", err)
	}
	if err == nil && !acquired {
		u := runningUIURL(paths)
		log.Info("OCPool уже запущен — открываю Web UI", "url", u)
		_ = openBrowser(u)
		return
	}

	a, err := newApp(paths, log, appOptions{minimized: *flagMinimized, port: *flagPort}, lock)
	if err != nil {
		log.Error("OCPool: ошибка запуска", "err", err)
		toast.Show("OCPool — ошибка запуска", err.Error())
		if lock != nil {
			lock.Release()
		}
		os.Exit(1)
	}
	code := a.run()
	os.Exit(code)
}

// newApp собирает все сервисы приложения.
func newApp(paths *config.Paths, log *slog.Logger, opts appOptions, lock *instance.Lock) (*App, error) {
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{paths: paths, log: log, opts: opts, lock: lock, ctx: ctx, cancel: cancel}

	cipher, err := crypto.LoadOrCreateMasterKey(paths.MasterKeyPath)
	if err != nil {
		return nil, fmt.Errorf("мастер-ключ: %w", err)
	}
	a.cipher = cipher

	store, err := storage.Open(paths.DBPath, cipher)
	if err != nil {
		return nil, fmt.Errorf("открытие БД: %w", err)
	}
	a.store = store

	if err := a.seed(ctx); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("инициализация БД: %w", err)
	}

	a.hub = events.NewHub()

	engine, err := rotator.NewEngine(ctx, store, a.hub, log)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("движок ротации: %w", err)
	}
	a.engine = engine

	a.net = netstack.NewManager(a.settingBool(storage.SettingUseUTLS, false))

	a.sb = singbox.NewManager(singbox.ManagerConfig{
		BinDir:     paths.BinDir,
		ConfigDir:  filepath.Join(paths.DataDir, "singbox"),
		Flavor:     a.setting(storage.SettingSingboxFlavor, "official"),
		BinaryPath: a.setting(storage.SettingSingboxPath, ""),
		Hub:        a.hub,
		HTTPClient: &http.Client{Timeout: 120 * time.Second},
	})

	a.proxyH = proxy.New(proxy.Options{
		Store:        store,
		Engine:       engine,
		Net:          a.net,
		Hub:          a.hub,
		Log:          log,
		LocalToken:   a.setting(storage.SettingLocalProxyToken, ""),
		DualAuth:     a.setting(storage.SettingDualAuthPools, "1") != "0",
		StreamIdle:   120 * time.Second,
		HedgeEnabled: true,
		HedgeDelay:   4 * time.Second,
	})

	a.aiStudio = aistudio.NewService(aistudio.ServiceConfig{
		Store:   store,
		Cipher:  cipher,
		Log:     log,
		DataDir: paths.DataDir,
		PortFn: func() int {
			v, _ := store.GetSetting(context.Background(), storage.SettingPort, strconv.Itoa(config.DefaultPort))
			return atoiDefault(v, config.DefaultPort)
		},
		TokenFn: func() string {
			v, _ := store.GetSetting(context.Background(), storage.SettingLocalProxyToken, "")
			return v
		},
	})

	a.updaterSvc = updater.New(version.Version)
	a.updaterSvc.Repo = updater.DefaultRepo
	a.updaterSvc.Token = func(ctx context.Context) string {
		return decryptGHToken(ctx, store, cipher)
	}
	a.updaterSvc.Hooks.Prepare = a.prepareForUpdate
	a.updaterSvc.Hooks.BeforeExit = func() {
		go func() {
			time.Sleep(600 * time.Millisecond)
			os.Exit(0)
		}()
	}

	a.apiSrv = api.New(api.Deps{
		Store:             store,
		Engine:            engine,
		Hub:               a.hub,
		Net:               a.net,
		Singbox:           a.sb,
		AIStudio:          a.aiStudio,
		Paths:             paths,
		Log:               log,
		Version:           version.Version,
		Updater:           updaterAdapter{svc: a.updaterSvc},
		Autostart:         autostartAdapter{},
		OnSettingsChanged: a.applySettings,
		OnSourceReset:     a.proxyH.ClearSourceCooldowns,
	})
	a.apiHandler = a.apiSrv.Handler()
	a.webHandler = web.Handler()
	return a, nil
}

// seed создаёт встроенные пулы и значения настроек по умолчанию.
func (a *App) seed(ctx context.Context) error {
	st := a.store
	for _, sp := range config.SeedPools() {
		if _, err := st.GetPool(ctx, sp.ID); errors.Is(err, storage.ErrNotFound) {
			strategy := sp.Strategy
			if strategy == "" {
				strategy = storage.StrategyBurstSticky
			}
			p := &storage.Pool{
				ID: sp.ID, Name: sp.Name, UpstreamBaseURL: sp.UpstreamBase,
				ProviderID: sp.ProviderID, Strategy: strategy,
				StickyTTLsec: 1800, MaxConcurrentPerKey: 1, MaxWaitExhaustedSec: 15,
				RPMSoftLimitDefault: 0, FreeOnly: sp.FreeOnly, HedgeEnabled: false, HedgeDelayMs: 4000,
				PrewarmConnections: true, IsDefault: sp.DefaultPool, Enabled: true,
			}
			if err := st.CreatePool(ctx, p); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}

	// Миграция встроенного фри-пула zen: legacy Zen-эндпоинт с API-ключами
	// отвечает 429 FreeUsageLimitError — переводим его на рабочий эндпоинт
	// бесплатных моделей (подробности в storage.MigrateZenPool).
	if _, err := st.MigrateZenPool(ctx); err != nil {
		return err
	}

	defaults := map[string]string{
		storage.SettingLanguage:         "ru",
		storage.SettingTheme:            "dark",
		storage.SettingPort:             strconv.Itoa(config.DefaultPort),
		storage.SettingAutoPortFallback: "1",
		storage.SettingUseUTLS:          "0",
		storage.SettingNotifications:    "1",
		storage.SettingAutoStart:        "0",
		storage.SettingDualAuthPools:    "1",
		storage.SettingFirstRunDone:     "0",
		storage.SettingSingboxFlavor:    "official",
	}
	for k, v := range defaults {
		cur, err := st.GetSetting(ctx, k, "")
		if err != nil {
			return err
		}
		if cur == "" {
			if err := st.SetSetting(ctx, k, v); err != nil {
				return err
			}
		}
	}

	tok, err := st.GetSetting(ctx, storage.SettingLocalProxyToken, "")
	if err != nil {
		return err
	}
	if tok == "" {
		tok, err = crypto.RandomToken(24)
		if err != nil {
			return err
		}
		if err := st.SetSetting(ctx, storage.SettingLocalProxyToken, tok); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) setting(key, def string) string {
	v, err := a.store.GetSetting(context.Background(), key, def)
	if err != nil || v == "" {
		return def
	}
	return v
}

func (a *App) settingBool(key string, def bool) bool {
	v := a.setting(key, "")
	if v == "" {
		return def
	}
	return v == "1" || v == "true"
}

// run запускает HTTP-сервер, фоновые задачи, трей и блокируется до выхода.
func (a *App) run() int {
	port := a.opts.port
	if port <= 0 {
		port = atoiDefault(a.setting(storage.SettingPort, strconv.Itoa(config.DefaultPort)), config.DefaultPort)
	}
	autoFallback := a.settingBool(storage.SettingAutoPortFallback, true)

	ln, actual, err := listenWithFallback(port, autoFallback)
	if err != nil {
		msg := fmt.Sprintf("Порт %d занят, а авто-фолбэк отключён. Освободите порт или включите auto_port_fallback.", port)
		a.log.Error(msg)
		toast.Show("OCPool — конфликт порта", msg)
		a.releaseOnly()
		return 1
	}
	a.port = actual
	if actual != port {
		msg := fmt.Sprintf("Порт %d занят — OCPool занял свободный порт %d", port, actual)
		a.log.Warn(msg)
		toast.Show("OCPool — конфликт порта", msg)
		_ = a.store.SetSetting(a.ctx, storage.SettingPort, strconv.Itoa(actual))
		a.resyncOpenCodePort(actual)
	}
	writeRuntime(a.paths, actual)

	mux := http.NewServeMux()
	mux.Handle("/api/v1/", a.apiHandler)
	mux.Handle("/v1/", a.proxyH)
	mux.Handle("/pool/", a.proxyH)
	mux.Handle("/ai-studio/", a.aiStudio.Handler())
	mux.Handle("/health", a.proxyH)
	mux.Handle("/healthz", a.proxyH)
	mux.Handle("/", a.webHandler)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	a.httpSrv = srv
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.log.Error("http сервер остановлен с ошибкой", "err", err)
		}
	}()

	a.log.Info("OCPool запущен",
		"url", fmt.Sprintf("http://127.0.0.1:%d", actual),
		"version", version.Version,
		"portable", a.paths.Portable,
		"repo", updater.DefaultRepo)

	// Поднимаем sing-box, если есть sidecar-прокси и установленное ядро.
	go a.startSingboxIfReady()
	// Прогреваем браузерный мост AI Studio (если cookies сохранены).
	go func() {
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(8 * time.Second):
		}
		ctx, cancel := context.WithTimeout(a.ctx, 75*time.Second)
		defer cancel()
		if err := a.aiStudio.Warm(ctx); err != nil {
			a.log.Debug("ai studio warm", "err", err)
		}
	}()
	a.background()

	if !a.opts.minimized {
		go a.openUI()
	}

	// На не-Windows ждём сигнал; на Windows блокируется цикл трея.
	if !isWindows() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-sig
			tray.Quit()
		}()
	}

	tray.Run(tray.Actions{
		OpenUI:           a.openUI,
		Quit:             a.Shutdown,
		SwitchStrategy:   a.switchStrategy,
		CheckUpdate:      func() { go a.checkUpdate(true) },
		UpdateNow:        func() { go a.updateNow() },
		AutostartEnabled: autostart.Enabled,
		SetAutostart: func(v bool) error {
			err := autostart.SetEnabled(v)
			if err == nil {
				val := "0"
				if v {
					val = "1"
				}
				_ = a.store.SetSetting(context.Background(), storage.SettingAutoStart, val)
			}
			return err
		},
		Status: a.trayStatus,
	})

	a.Shutdown()
	return 0
}

// background запускает фоновые циклы обслуживания.
func (a *App) background() {
	ctx := a.ctx

	// Автоочистка журнала (14 дней) — раз в сутки.
	go func() {
		a.pruneLogs()
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.pruneLogs()
			}
		}
	}()

	// Автопроверка обновлений раз в 24 часа.
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		a.autoUpdateCheck()
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.autoUpdateCheck()
			}
		}
	}()

	// Zen Model Drift Detection раз в 12 часов.
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(45 * time.Second):
		}
		a.checkModelDrift()
		t := time.NewTicker(12 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				a.checkModelDrift()
			}
		}
	}()

	// Pre-warm HTTP/2 keep-alive соединений.
	go a.prewarmLoop()

	// Автообновление URL-подписок прокси.
	go a.subscriptionLoop()

	// Wake-recovery: WM_POWERBROADCAST (Windows) + детектор скачка часов.
	_, _ = power.Start(ctx, a.handleResume)
	det := netstack.NewWakeDetector(a.handleResume)
	go det.Run(ctx)
}

func (a *App) pruneLogs() {
	if n, err := a.store.PruneLogs(a.ctx, 14); err == nil && n > 0 {
		a.log.Info("журнал очищен", "removed", n)
	}
}

func (a *App) autoUpdateCheck() {
	ctx, cancel := context.WithTimeout(a.ctx, 25*time.Second)
	defer cancel()
	info, err := a.updaterSvc.Check(ctx)
	if err != nil {
		a.log.Debug("автопроверка обновлений", "err", err)
		return
	}
	_ = a.store.SetSetting(a.ctx, storage.SettingLastUpdateCheck, time.Now().UTC().Format(time.RFC3339))
	if info.UpdateAvailable {
		a.notifyUpdate(info)
	}
}

func (a *App) notifyUpdate(info *updater.Info) {
	a.updateMu.Lock()
	already := a.lastNotifiedVer == info.LatestVersion
	if !already {
		a.lastNotifiedVer = info.LatestVersion
	}
	a.updateMu.Unlock()
	a.hub.Publish(events.TypeUpdate, map[string]any{"event": "available", "info": info})
	if !already && a.settingBool(storage.SettingNotifications, true) {
		toast.Show("OCPool — доступно обновление", "Версия "+info.LatestVersion+" уже вышла. Обновите в Web UI или трее.")
	}
}

func (a *App) checkUpdate(notify bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	info, err := a.updaterSvc.Check(ctx)
	if err != nil {
		a.log.Warn("проверка обновлений", "err", err)
		if notify {
			toast.Show("OCPool — обновления", "Не удалось проверить: "+err.Error())
		}
		a.hub.Publish(events.TypeUpdate, map[string]any{"event": "check_failed", "error": err.Error()})
		return
	}
	_ = a.store.SetSetting(context.Background(), storage.SettingLastUpdateCheck, time.Now().UTC().Format(time.RFC3339))
	if info.UpdateAvailable {
		if notify {
			toast.Show("OCPool — доступно обновление", "Версия "+info.LatestVersion+" готова к установке")
		}
		a.notifyUpdate(info)
		return
	}
	if notify {
		toast.Show("OCPool", "Установлена последняя версия ("+version.Version+")")
	}
	a.hub.Publish(events.TypeUpdate, map[string]any{"event": "up_to_date", "info": info})
}

func (a *App) updateNow() {
	err := a.updaterSvc.Apply(context.Background(), func(stage string, percent int, msg string) {
		a.hub.Publish(events.TypeUpdate, map[string]any{"stage": stage, "percent": percent, "message": msg})
		a.log.Info("обновление", "stage", stage, "percent", percent, "msg", msg)
	})
	if err != nil {
		a.log.Warn("обновление не выполнено", "err", err)
		toast.Show("OCPool — обновление", err.Error())
		a.hub.Publish(events.TypeUpdate, map[string]any{"event": "error", "error": err.Error()})
	}
}

// checkModelDrift сверяет модели конфига OpenCode с upstream /models.
func (a *App) checkModelDrift() {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	det, err := opencode.Detect(nil)
	if err != nil {
		return
	}
	cfgModels, err := opencode.ReadConfigModels(det.RecommendedPath, opencode.ProviderID)
	if err != nil || len(cfgModels) == 0 {
		return // провайдер не настроен — дрейф неактуален
	}
	pool, err := a.store.GetDefaultPool(ctx)
	if err != nil {
		return
	}
	accs, err := a.store.ListAccounts(ctx, pool.ID)
	if err != nil || len(accs) == 0 {
		return
	}
	var key string
	for _, acc := range accs {
		if acc.APIKey != "" && acc.State != storage.StateInvalid && acc.State != storage.StateDisabled {
			key = acc.APIKey
			break
		}
	}
	if key == "" {
		return
	}
	models, err := opencode.FetchUpstreamModels(ctx, pool.UpstreamBaseURL, key, &http.Client{Timeout: 20 * time.Second})
	if err != nil {
		return
	}
	var upIDs []string
	for _, m := range models {
		// Free-only пул отдаёт в OpenCode только бесплатные модели — сверяем с тем же списком.
		if pool.FreeOnly && !config.IsFreeModelID(m.ID) {
			continue
		}
		upIDs = append(upIDs, m.ID)
	}
	drift := opencode.CompareModels(cfgModels, upIDs)
	if drift.Drifted {
		a.log.Info("Zen Model Drift: список моделей изменился", "added", len(drift.Added), "removed", len(drift.Removed))
		a.hub.Publish(events.TypeNotification, map[string]any{
			"level": "warning", "kind": "model_drift",
			"message": fmt.Sprintf("Список моделей изменился: +%d / -%d. Синхронизируйте конфигурацию OpenCode.", len(drift.Added), len(drift.Removed)),
			"added":   drift.Added, "removed": drift.Removed,
		})
		a.hub.Publish(events.TypeOpencode, map[string]any{"kind": "model_drift", "drift": drift})
	}
}

// prewarmLoop периодически прогревает TLS/HTTP2-соединения активных ключей.
func (a *App) prewarmLoop() {
	t := time.NewTicker(90 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			a.prewarmOnce()
		}
	}
}

func (a *App) prewarmOnce() {
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	pools, err := a.store.ListPools(ctx)
	if err != nil {
		return
	}
	for _, p := range pools {
		if !p.PrewarmConnections || !p.Enabled {
			continue
		}
		origin := originOf(p.UpstreamBaseURL)
		if origin == "" {
			continue
		}
		accs, err := a.store.ListActiveForRotation(ctx, p.ID)
		if err != nil {
			continue
		}
		count := 0
		for _, acc := range accs {
			if acc.State != storage.StateActive {
				continue
			}
			if count >= 25 {
				break
			}
			count++
			proxyURL, _, perr := proxy.ResolveProxyURL(ctx, a.store, acc)
			if perr != nil {
				continue
			}
			tp, terr := a.net.Get(netstack.TransportConfig{Key: acc.ID, ProxyURL: proxyURL})
			if terr != nil {
				continue
			}
			wctx, wcancel := context.WithTimeout(ctx, 15*time.Second)
			_ = netstack.Warm(wctx, tp, origin)
			wcancel()
		}
	}
}

// subscriptionLoop обновляет URL-подписки прокси (раз в auto_update_hours).
func (a *App) subscriptionLoop() {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-t.C:
			a.updateDueSubscriptions()
		}
	}
}

func (a *App) updateDueSubscriptions() {
	ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
	defer cancel()
	subs, err := a.store.ListSubscriptions(ctx)
	if err != nil {
		return
	}
	client := &http.Client{Timeout: 30 * time.Second}
	for _, sub := range subs {
		hours := sub.AutoUpdateHours
		if hours <= 0 {
			hours = 24
		}
		if sub.LastUpdatedAt != nil && time.Since(*sub.LastUpdatedAt) < time.Duration(hours)*time.Hour {
			continue
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, sub.URL, nil)
		if rerr != nil {
			continue
		}
		resp, derr := client.Do(req)
		if derr != nil {
			a.log.Debug("подписка недоступна", "sub", sub.ID, "err", derr)
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		nodes, perr := singbox.ParseSubscription(string(body))
		if perr != nil || len(nodes) == 0 {
			continue
		}
		var uris []string
		for _, n := range nodes {
			if n.Raw != "" {
				uris = append(uris, n.Raw)
			}
		}
		created, skipped, errs := a.store.BulkCreateProxies(ctx, uris, &sub.ID)
		_ = a.store.MarkSubscriptionUpdated(ctx, sub.ID, time.Now().UTC())
		a.log.Info("подписка обновлена", "sub", sub.Name, "created", created, "skipped", skipped, "errors", len(errs))
	}
}

// handleResume вызывается при выходе Windows из сна.
func (a *App) handleResume() {
	a.log.Info("пробуждение системы — сброс keep-alive пулов и ложных cooldown")
	a.net.CloseIdle()
	cleared := a.engine.ClearSoftCooldowns(a.ctx)
	a.engine.Invalidate("")
	if a.sb != nil && a.sb.Status().Installed && !a.sb.Status().Running {
		if _, err := os.Stat(filepath.Join(a.paths.DataDir, "singbox", "config.json")); err == nil {
			_ = a.sb.Start(a.ctx)
		}
	}
	a.hub.Publish(events.TypeLog, map[string]any{
		"message": "resume after sleep", "cleared_cooldowns": cleared,
	})
}

func (a *App) startSingboxIfReady() {
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	defer cancel()
	if !a.hasSidecarProxies(ctx) {
		return
	}
	if !a.sb.Status().Installed {
		a.log.Info("sing-box: найдены sidecar-прокси, но ядро не установлено — установите его в Web UI")
		return
	}
	if err := a.apiSrv.RebuildSingboxConfig(ctx); err != nil {
		a.log.Warn("sing-box: конфиг не собран", "err", err)
		return
	}
	if !a.sb.Status().Running {
		if err := a.sb.Start(ctx); err != nil {
			a.log.Warn("sing-box: запуск не удался", "err", err)
		}
	}
}

func (a *App) hasSidecarProxies(ctx context.Context) bool {
	proxies, err := a.store.ListProxies(ctx)
	if err != nil {
		return false
	}
	for _, p := range proxies {
		switch p.Protocol {
		case "vless", "vmess", "trojan", "ss", "hy2", "hysteria2", "tuic", "wg", "awg", "masque":
			return true
		}
	}
	return false
}

// applySettings переприменяет настройки к компонентам (вызывается API после PUT).
func (a *App) applySettings(ctx context.Context) {
	a.net.SetUTLS(a.settingBool(storage.SettingUseUTLS, false))
	a.proxyH.SetDualAuth(a.settingBool(storage.SettingDualAuthPools, true))
	a.proxyH.SetToken(a.setting(storage.SettingLocalProxyToken, ""))
	a.sb.SetFlavor(a.setting(storage.SettingSingboxFlavor, "official"))
	a.sb.SetBinaryPath(a.setting(storage.SettingSingboxPath, ""))
	a.engine.Invalidate("")
}

func (a *App) openUI() {
	u := fmt.Sprintf("http://127.0.0.1:%d/", a.port)
	if err := openBrowser(u); err != nil {
		a.log.Debug("не удалось открыть браузер", "err", err)
	}
}

func (a *App) switchStrategy(strategy string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := a.store.GetDefaultPool(ctx)
	if err != nil {
		return
	}
	p.Strategy = strategy
	if err := a.store.UpdatePool(ctx, p); err != nil {
		a.log.Warn("смена стратегии", "err", err)
		return
	}
	a.engine.Invalidate(p.ID)
	a.hub.Publish(events.TypeNotification, map[string]any{
		"level": "info", "message": "Стратегия ротации изменена: " + strategy,
	})
}

func (a *App) trayStatus() tray.Status {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	live, total := 0, 0
	if accs, err := a.store.ListAccounts(ctx, ""); err == nil {
		for _, acc := range accs {
			if acc.State == storage.StateDisabled {
				continue
			}
			total++
			if acc.State == storage.StateActive || acc.State == storage.StateSoftRPM {
				live++
			}
		}
	}
	strategy := ""
	if p, err := a.store.GetDefaultPool(ctx); err == nil {
		strategy = p.Strategy
	}
	return tray.Status{
		Healthy:   a.httpSrv != nil,
		LiveKeys:  live,
		TotalKeys: total,
		RPM:       a.engine.PoolCurrentRPM(""),
		Strategy:  strategy,
		Version:   version.Version,
	}
}

// prepareForUpdate — остановка сервисов перед самозаменой exe (вызывается updater).
func (a *App) prepareForUpdate() error {
	a.Shutdown()
	return nil
}

// Shutdown корректно останавливает все сервисы (идемпотентно).
func (a *App) Shutdown() {
	a.shutdownOnce.Do(func() {
		a.log.Info("OCPool: остановка сервисов")
		a.cancel()
		if a.httpSrv != nil {
			_ = a.httpSrv.Close()
		}
		if a.sb != nil {
			_ = a.sb.Close()
		}
		if a.aiStudio != nil {
			a.aiStudio.Stop()
		}
		if a.engine != nil {
			a.engine.Close()
		}
		if a.net != nil {
			a.net.CloseAll()
		}
		if a.store != nil {
			_ = a.store.Close()
		}
		if a.lock != nil {
			a.lock.Release()
		}
		if a.paths != nil {
			_ = os.Remove(a.paths.RuntimePath)
		}
	})
}

// releaseOnly освобождает мьютекс при фатальной ошибке старта.
func (a *App) releaseOnly() {
	if a.lock != nil {
		a.lock.Release()
	}
	if a.store != nil {
		_ = a.store.Close()
	}
}

// resyncOpenCodePort обновляет baseURL провайдера opencode-free-pool при смене порта.
func (a *App) resyncOpenCodePort(newPort int) {
	det, err := opencode.Detect(nil)
	if err != nil {
		return
	}
	token := a.setting(storage.SettingLocalProxyToken, "")
	for _, f := range det.Files {
		if !f.Exists {
			continue
		}
		raw, rerr := os.ReadFile(f.Path)
		if rerr != nil {
			continue
		}
		content := string(raw)
		if !strings.Contains(content, opencode.ProviderID) {
			continue
		}
		poolID := "go"
		if strings.Contains(content, "/pool/zen/v1") {
			poolID = "zen"
		}
		canonical := "opencode-go"
		if poolID == "zen" {
			canonical = "opencode"
		}
		base := fmt.Sprintf("http://127.0.0.1:%d/pool/%s/v1", newPort, poolID)
		if _, err := opencode.ApplyPatch(f.Path, opencode.PatchOptions{
			BaseURL: base, APIKey: token, Canonical: canonical,
		}); err != nil {
			a.log.Warn("resync OpenCode baseURL", "path", f.Path, "err", err)
		} else {
			a.log.Info("OpenCode baseURL обновлён под новый порт", "path", f.Path, "base", base)
		}
	}
}

// ---------- адаптеры ----------

type updaterAdapter struct{ svc *updater.Service }

func (u updaterAdapter) Check(ctx context.Context) (*api.UpdateInfo, error) {
	info, err := u.svc.Check(ctx)
	if err != nil {
		return nil, err
	}
	return &api.UpdateInfo{
		CurrentVersion:  info.CurrentVersion,
		LatestVersion:   info.LatestVersion,
		UpdateAvailable: info.UpdateAvailable,
		ReleaseNotes:    info.ReleaseNotes,
		PublishedAt:     info.PublishedAt,
		AssetName:       info.AssetName,
	}, nil
}

func (u updaterAdapter) Apply(ctx context.Context, progress func(stage string, percent int, message string)) error {
	return u.svc.Apply(ctx, progress)
}

type autostartAdapter struct{}

func (autostartAdapter) Enabled() bool           { return autostart.Enabled() }
func (autostartAdapter) SetEnabled(v bool) error { return autostart.SetEnabled(v) }

// ---------- служебные помощники ----------

func listenWithFallback(port int, autoFallback bool) (net.Listener, int, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", config.DefaultHost, port))
	if err == nil {
		return ln, port, nil
	}
	if !autoFallback {
		return nil, 0, err
	}
	ln2, err2 := net.Listen("tcp", config.DefaultHost+":0")
	if err2 != nil {
		return nil, 0, err2
	}
	return ln2, ln2.Addr().(*net.TCPAddr).Port, nil
}

type runtimeInfo struct {
	Port      int    `json:"port"`
	PID       int    `json:"pid"`
	URL       string `json:"url"`
	StartedAt string `json:"started_at"`
}

func writeRuntime(paths *config.Paths, port int) {
	info := runtimeInfo{
		Port:      port,
		PID:       os.Getpid(),
		URL:       fmt.Sprintf("http://127.0.0.1:%d/", port),
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(paths.RuntimePath, b, 0o600)
}

func runningUIURL(paths *config.Paths) string {
	if b, err := os.ReadFile(paths.RuntimePath); err == nil {
		var info runtimeInfo
		if json.Unmarshal(b, &info) == nil && info.Port > 0 {
			return fmt.Sprintf("http://127.0.0.1:%d/", info.Port)
		}
	}
	return fmt.Sprintf("http://127.0.0.1:%d/", config.DefaultPort)
}

func decryptGHToken(ctx context.Context, st *storage.Store, cipher *crypto.Cipher) string {
	raw, _ := st.GetSetting(ctx, storage.SettingGithubToken, "")
	if !strings.HasPrefix(raw, "enc:") {
		return ""
	}
	hexStr := strings.TrimPrefix(raw, "enc:")
	b, err := hexDecode(hexStr)
	if err != nil {
		return ""
	}
	plain, err := cipher.Decrypt(b)
	if err != nil {
		return ""
	}
	return string(plain)
}

func hexDecode(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, errors.New("odd hex length")
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		hi, err1 := hexNibble(s[i*2])
		lo, err2 := hexNibble(s[i*2+1])
		if err1 != nil || err2 != nil {
			return nil, errors.New("bad hex")
		}
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func hexNibble(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, errors.New("bad hex")
}

func originOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func atoiDefault(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 || n > 65535 {
		return def
	}
	return n
}

// ---------- логирование ----------

func setupLogger(paths *config.Paths, console io.Writer) *slog.Logger {
	level := slog.LevelInfo
	if strings.TrimSpace(os.Getenv("OCPOOL_DEBUG")) != "" {
		level = slog.LevelDebug
	}
	rot := &lumberjack.Logger{
		Filename:   paths.LogFilePath,
		MaxSize:    10,
		MaxBackups: 5,
		MaxAge:     14,
		Compress:   true,
	}
	fileHandler := slog.NewJSONHandler(rot, &slog.HandlerOptions{Level: level})
	handlers := []slog.Handler{fileHandler}
	if console != nil {
		handlers = append(handlers, slog.NewTextHandler(console, &slog.HandlerOptions{Level: level}))
	}
	return slog.New(teeHandler{handlers: handlers})
}

type teeHandler struct{ handlers []slog.Handler }

func (t teeHandler) Enabled(ctx context.Context, l slog.Level) bool {
	for _, h := range t.handlers {
		if h.Enabled(ctx, l) {
			return true
		}
	}
	return false
}

func (t teeHandler) Handle(ctx context.Context, r slog.Record) error {
	for _, h := range t.handlers {
		if h.Enabled(ctx, r.Level) {
			_ = h.Handle(ctx, r.Clone())
		}
	}
	return nil
}

func (t teeHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	next := make([]slog.Handler, len(t.handlers))
	for i, h := range t.handlers {
		next[i] = h.WithAttrs(attrs)
	}
	return teeHandler{handlers: next}
}

func (t teeHandler) WithGroup(name string) slog.Handler {
	next := make([]slog.Handler, len(t.handlers))
	for i, h := range t.handlers {
		next[i] = h.WithGroup(name)
	}
	return teeHandler{handlers: next}
}
