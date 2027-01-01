package aistudio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Ошибки моста/браузера.
var (
	ErrNoChrome     = errors.New("Google Chrome не найден в системе")
	ErrNotLoggedIn  = errors.New("AI Studio: веб-сессия не активна — обновите cookies (нужен вход в Google в Chrome)")
	ErrBridgeDown   = errors.New("AI Studio: браузерный мост не запущен")
	ErrChatTimeout  = errors.New("AI Studio: модель не ответила за отведённое время")
	ErrPromptFailed = errors.New("AI Studio: не удалось отправить запрос в Playground")
)

const (
	aiStudioChatURL = "https://aistudio.google.com/prompts/new_chat"
	chatTimeout     = 240 * time.Second
	pageReadyWait   = 35 * time.Second
	// maxWorkers — сколько вкладок Chrome обслуживают запросы параллельно
	// (лид-сессия + субагенты + служебные вызовы OpenCode не ждут друг друга).
	maxWorkers = 4
)

// UpstreamStatusError — ошибка генерации на стороне AI Studio (403/429/5xx).
type UpstreamStatusError struct {
	Status  int
	Message string
}

func (e *UpstreamStatusError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("AI Studio HTTP %d: %s", e.Status, msg)
}

// BridgeConfig — параметры браузерного моста AI Studio.
type BridgeConfig struct {
	ChromePath  string // пусто — найти автоматически
	UserDataDir string // отдельный профиль Chrome (не трогаем профиль пользователя)
	Log         *slog.Logger
	// OnFreshCookies вызывается, когда мост получил из браузера свежие
	// (ротированные Google) cookies — их нужно сохранить в хранилище OCPool.
	OnFreshCookies func(cookie string)
}

// Bridge управляет отдельным окном Chrome и через CDP (WebSocket) отправляет
// промпты в Playground AI Studio. Запросы обслуживает пул вкладок (воркеров):
// несколько одновременных запросов (сессия + субагенты) не ждут друг друга.
type Bridge struct {
	cfg BridgeConfig
	log *slog.Logger

	mu   sync.Mutex // жизненный цикл Chrome и пула воркеров
	cond *sync.Cond // ожидание свободного воркера

	chromePath string
	userDir    string
	cmd        *exec.Cmd
	port       int
	workers    []*cdpWorker
	workerSeq  int

	// appliedCookie — cookies, последними инжектированными в контекст браузера
	// (пусто — используется сессия из профиля моста).
	appliedCookie string

	// modelMu сериализует смену модели (localStorage общий для всех вкладок).
	modelMu sync.Mutex

	running  atomic.Bool
	loggedIn atomic.Bool
	lastErr  atomic.Value // string
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcReply struct {
	Result json.RawMessage
	Error  *rpcError
}

type rpcEnvelope struct {
	ID     int64           `json:"id,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type genWaiter struct {
	ch chan genEvent
}

type genEvent struct {
	status  int
	text    string
	message string
	err     error
}

// cdpWorker — одна вкладка Chrome со своим CDP-соединением и своим Playground.
type cdpWorker struct {
	id   int
	conn *websocket.Conn
	busy bool // под Bridge.mu
	dead atomic.Bool

	writeMu sync.Mutex
	rpcMu   sync.Mutex
	rpcSeq  int64
	pending map[int64]chan rpcReply

	evMu   sync.Mutex
	gen    map[string]int
	waiter *genWaiter

	loadedMu    sync.Mutex
	loadedModel string // модель, реально загруженная на странице вкладки
}

func (w *cdpWorker) getLoadedModel() string {
	w.loadedMu.Lock()
	defer w.loadedMu.Unlock()
	return w.loadedModel
}

func (w *cdpWorker) setLoadedModel(m string) {
	w.loadedMu.Lock()
	w.loadedModel = m
	w.loadedMu.Unlock()
}

// NewBridge создаёт мост (браузер запускается лениво при первом запросе).
func NewBridge(cfg BridgeConfig) *Bridge {
	log := cfg.Log
	if log == nil {
		log = slog.Default()
	}
	b := &Bridge{
		cfg:        cfg,
		log:        log,
		chromePath: cfg.ChromePath,
		userDir:    cfg.UserDataDir,
	}
	b.cond = sync.NewCond(&b.mu)
	b.lastErr.Store("")
	return b
}

// Running сообщает, запущен ли браузер моста.
func (b *Bridge) Running() bool { return b.running.Load() }

// LoggedIn сообщает, подтверждён ли вход в AI Studio в последней сессии.
func (b *Bridge) LoggedIn() bool { return b.loggedIn.Load() }

// LastError возвращает последнюю ошибку моста (для статуса в UI).
func (b *Bridge) LastError() string {
	if v, ok := b.lastErr.Load().(string); ok {
		return v
	}
	return ""
}

func (b *Bridge) setErr(err error) {
	if err == nil {
		b.lastErr.Store("")
		return
	}
	b.lastErr.Store(err.Error())
}

// Stop закрывает соединения и завершает процесс Chrome (идемпотентно).
func (b *Bridge) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
}

func (b *Bridge) stopLocked() {
	for _, w := range b.workers {
		w.dead.Store(true)
		if w.conn != nil {
			_ = w.conn.Close(websocket.StatusNormalClosure, "bye")
		}
	}
	b.workers = nil
	if b.cmd != nil && b.cmd.Process != nil {
		b.stopChromeLocked(b.cmd)
		b.cmd = nil
		_ = os.Remove(b.pidFile())
	}
	b.running.Store(false)
	b.loggedIn.Store(false)
	b.appliedCookie = ""
	b.cond.Broadcast()
}

// stopChromeLocked мягко закрывает Chrome (WM_CLOSE), чтобы он успел сбросить
// на диск cookies (включая ротацию __Secure-1PSIDTS), и только потом убивает.
func (b *Bridge) stopChromeLocked(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	signalCloseProcessTree(pid)
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
		return
	case <-time.After(5 * time.Second):
	}
	killProcessTree(pid)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

// pidFile — файл с PID браузера моста (для очистки осиротевшего Chrome).
func (b *Bridge) pidFile() string {
	return filepath.Join(filepath.Dir(b.userDir), "aistudio-bridge.pid")
}

// EnsureRunning поднимает браузер (если нужно), открывает Playground AI Studio
// с сессией из профиля моста или с переданными cookies и проверяет вход.
func (b *Bridge) EnsureRunning(ctx context.Context, cookie string) error {
	w, err := b.acquireWorker(ctx)
	if err != nil {
		b.setErr(err)
		return err
	}
	defer b.releaseWorker(w)
	rctx, rcancel := context.WithTimeout(ctx, 75*time.Second)
	err = b.ensureReady(rctx, w, cookie)
	rcancel()
	if err != nil {
		b.setErr(err)
		return err
	}
	b.setErr(nil)
	return nil
}

// acquireWorker выдаёт свободный воркер (создаёт вкладку, пока пул не полон).
// Если все заняты — ждёт освобождения до отмены ctx.
func (b *Bridge) acquireWorker(ctx context.Context) (*cdpWorker, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		if err := b.ensureChromeLocked(ctx); err != nil {
			return nil, err
		}
		live := 0
		var free *cdpWorker
		for _, w := range b.workers {
			if w.dead.Load() {
				continue
			}
			live++
			if !w.busy {
				free = w
			}
		}
		if free != nil {
			free.busy = true
			return free, nil
		}
		if live < maxWorkers {
			w, err := b.spawnWorkerLocked(ctx)
			if err != nil {
				// Возможно, Chrome умер — перезапускаем его один раз.
				b.stopLocked()
				if e2 := b.ensureChromeLocked(ctx); e2 == nil {
					if w2, e3 := b.spawnWorkerLocked(ctx); e3 == nil {
						w2.busy = true
						return w2, nil
					}
				}
				return nil, err
			}
			w.busy = true
			return w, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Все воркеры заняты: ждём освобождения или отмены контекста.
		waitCh := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				b.mu.Lock()
				b.cond.Broadcast()
				b.mu.Unlock()
			case <-waitCh:
			}
		}()
		b.cond.Wait()
		close(waitCh)
	}
}

func (b *Bridge) releaseWorker(w *cdpWorker) {
	b.mu.Lock()
	if w != nil {
		if w.dead.Load() {
			b.dropWorkerLocked(w)
		} else {
			w.busy = false
		}
	}
	b.cond.Broadcast()
	b.mu.Unlock()
}

func (b *Bridge) dropWorkerLocked(w *cdpWorker) {
	out := b.workers[:0]
	for _, x := range b.workers {
		if x != w {
			out = append(out, x)
		}
	}
	b.workers = out
}

// ensureChromeLocked поднимает Chrome (без вкладок), если он ещё не запущен.
func (b *Bridge) ensureChromeLocked(ctx context.Context) error {
	if b.cmd != nil && b.cmd.Process != nil && b.running.Load() {
		return nil
	}
	if b.chromePath == "" {
		b.chromePath = FindChrome()
	}
	if b.chromePath == "" {
		return ErrNoChrome
	}
	if b.cmd != nil || len(b.workers) > 0 {
		b.stopLocked()
	}
	if err := os.MkdirAll(b.userDir, 0o700); err != nil {
		return fmt.Errorf("каталог профиля Chrome: %w", err)
	}
	port, err := freePort()
	if err != nil {
		return err
	}
	// Подчистим Chrome моста, оставшийся от прошлого запуска OCPool (жёсткое завершение).
	killStaleBridge(b.pidFile())
	args := []string{
		"--remote-debugging-port=" + strconv.Itoa(port),
		"--user-data-dir=" + b.userDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-sync",
		"--lang=en-US",
		"--window-size=560,420",
		"--window-position=60,60",
		"about:blank",
	}
	cmd := exec.Command(b.chromePath, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("запуск Chrome: %w", err)
	}
	b.cmd = cmd
	b.port = port
	_ = os.WriteFile(b.pidFile(), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)

	base := "http://127.0.0.1:" + strconv.Itoa(port)
	if err := waitHTTP(ctx, base+"/json/version", 25*time.Second); err != nil {
		b.stopLocked()
		return fmt.Errorf("Chrome DevTools не поднялся: %w", err)
	}
	b.running.Store(true)
	minimizeProcessWindows(cmd.Process.Pid)
	return nil
}

// spawnWorkerLocked создаёт новую вкладку Chrome и CDP-соединение к ней.
func (b *Bridge) spawnWorkerLocked(ctx context.Context) (*cdpWorker, error) {
	base := "http://127.0.0.1:" + strconv.Itoa(b.port)
	wsURL, err := newPageTarget(ctx, base)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, _, derr := websocket.Dial(dctx, wsURL, nil)
	cancel()
	if derr != nil {
		return nil, fmt.Errorf("CDP websocket: %w", derr)
	}
	conn.SetReadLimit(32 << 20)
	b.workerSeq++
	w := &cdpWorker{
		id:      b.workerSeq,
		conn:    conn,
		pending: make(map[int64]chan rpcReply),
		gen:     make(map[string]int),
	}
	// Чтение CDP-соединения запускаем до первых RPC-вызовов.
	go b.readLoop(w)
	for _, m := range []string{"Network.enable", "Page.enable"} {
		if _, err := w.call(ctx, m, map[string]any{}); err != nil {
			_ = conn.Close(websocket.StatusNormalClosure, "init failed")
			return nil, err
		}
	}
	b.workers = append(b.workers, w)
	return w, nil
}

// ensureReady открывает свежий Playground и проверяет вход; при необходимости
// инжектит cookies и повторяет. После успеха экспортирует свежие cookies.
func (b *Bridge) ensureReady(ctx context.Context, w *cdpWorker, cookie string) error {
	// Пользователь прислал новые cookies — переинжектим в контекст браузера.
	b.mu.Lock()
	needReinject := cookie != "" && b.appliedCookie != "" && b.appliedCookie != cookie
	if needReinject {
		b.appliedCookie = cookie
		for _, x := range b.workers {
			x.setLoadedModel("")
		}
	}
	b.mu.Unlock()
	if needReinject {
		if err := w.setCookies(ctx, cookie); err != nil {
			return err
		}
	}
	err := w.openNewChat(ctx)
	if err == nil {
		b.loggedIn.Store(true)
		b.exportFreshCookies(ctx, w)
		return nil
	}
	if errors.Is(err, ErrNotLoggedIn) && cookie != "" {
		b.mu.Lock()
		need := b.appliedCookie != cookie
		b.mu.Unlock()
		if need {
			if serr := w.setCookies(ctx, cookie); serr != nil {
				return serr
			}
			b.mu.Lock()
			b.appliedCookie = cookie
			for _, x := range b.workers {
				x.setLoadedModel("")
			}
			b.mu.Unlock()
			if err2 := w.openNewChat(ctx); err2 != nil {
				return err2
			}
			b.loggedIn.Store(true)
			b.exportFreshCookies(ctx, w)
			return nil
		}
	}
	if errors.Is(err, ErrNotLoggedIn) {
		b.loggedIn.Store(false)
	}
	return err
}

// exportFreshCookies забирает актуальные cookies веб-сессии из браузера моста
// и отдаёт их в OnFreshCookies (сохранение в хранилище OCPool).
func (b *Bridge) exportFreshCookies(ctx context.Context, w *cdpWorker) {
	if b.cfg.OnFreshCookies == nil {
		return
	}
	raw, err := w.call(ctx, "Network.getAllCookies", map[string]any{})
	if err != nil {
		return
	}
	var res struct {
		Cookies []struct {
			Name    string  `json:"name"`
			Value   string  `json:"value"`
			Domain  string  `json:"domain"`
			Expires float64 `json:"expires"`
		} `json:"cookies"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return
	}
	now := float64(time.Now().Unix())
	pairs := make([]string, 0, 24)
	seen := map[string]bool{}
	for _, c := range res.Cookies {
		if c.Domain != ".google.com" || c.Name == "" || c.Value == "" {
			continue
		}
		if strings.HasPrefix(c.Name, "__Host-") || seen[c.Name] {
			continue
		}
		if c.Expires > 0 && c.Expires < now {
			continue
		}
		seen[c.Name] = true
		pairs = append(pairs, c.Name+"="+c.Value)
	}
	if len(pairs) == 0 {
		return
	}
	sort.Strings(pairs)
	b.cfg.OnFreshCookies(strings.Join(pairs, "; "))
}

// Chat отправляет prompt в Playground AI Studio под моделью model и
// возвращает текст ответа. Запрос обслуживается на свободном воркере.
func (b *Bridge) Chat(ctx context.Context, cookie, model, prompt string) (string, error) {
	w, err := b.acquireWorker(ctx)
	if err != nil {
		b.setErr(err)
		return "", err
	}
	defer b.releaseWorker(w)

	rctx, rcancel := context.WithTimeout(ctx, 75*time.Second)
	err = b.ensureReady(rctx, w, cookie)
	rcancel()
	if err != nil {
		b.setErr(err)
		return "", err
	}
	mctx, mcancel := context.WithTimeout(ctx, 75*time.Second)
	err = b.ensureModel(mctx, w, model)
	mcancel()
	if err != nil {
		b.setErr(err)
		return "", err
	}
	w.resetGen()

	waiter := &genWaiter{ch: make(chan genEvent, 8)}
	w.setWaiter(waiter)
	defer w.setWaiter(nil)

	sctx, scancel := context.WithTimeout(ctx, 30*time.Second)
	err = w.sendPrompt(sctx, prompt)
	scancel()
	if err != nil {
		b.setErr(err)
		return "", err
	}

	timer := time.NewTimer(chatTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
			b.setErr(ErrChatTimeout)
			return "", ErrChatTimeout
		case ev := <-waiter.ch:
			if ev.err != nil {
				b.setErr(ev.err)
				return "", ev.err
			}
			if ev.status == http.StatusOK {
				if ev.text != "" {
					b.setErr(nil)
					b.exportFreshCookies(ctx, w)
					return ev.text, nil
				}
				continue // пустой/нечитаемый чанк — ждём следующий
			}
			if ev.status != 0 {
				se := &UpstreamStatusError{Status: ev.status, Message: ev.message}
				b.setErr(se)
				return "", se
			}
		}
	}
}

// ensureModel выставляет модель Playground через localStorage
// (aiStudioUserPreference.promptModel) и перезагружает вкладку при смене.
func (b *Bridge) ensureModel(ctx context.Context, w *cdpWorker, model string) error {
	want := "models/" + strings.TrimPrefix(model, "models/")
	if w.getLoadedModel() == want {
		return nil
	}
	// Сериализуем смену модели: localStorage общий для всех вкладок профиля.
	b.modelMu.Lock()
	defer b.modelMu.Unlock()
	js := fmt.Sprintf(`(() => {
		const KEY = 'aiStudioUserPreference';
		let p = {};
		try { p = JSON.parse(localStorage.getItem(KEY) || '{}') || {}; } catch (e) { p = {}; }
		if (p.promptModel === %q) return 'same';
		p.promptModel = %q;
		localStorage.setItem(KEY, JSON.stringify(p));
		return 'changed';
	})()`, want, want)
	res, err := w.eval(ctx, js)
	if err != nil {
		return err
	}
	// Что реально загружено на вкладке — видно по карточке модели в Run settings.
	card, _ := w.eval(ctx, `(() => { const el = document.querySelector('.model-selector-card'); return el ? el.innerText : ''; })()`)
	cardModel := strings.TrimPrefix(want, "models/")
	if res == "changed" || !strings.Contains(card, cardModel) {
		if err := w.openNewChat(ctx); err != nil {
			return err
		}
	}
	w.setLoadedModel(want)
	return nil
}

// ---------- воркер ----------

type pageState struct {
	Textarea bool   `json:"ta"`
	Account  bool   `json:"acc"`
	URL      string `json:"url"`
}

// setCookies инжектит cookies веб-сессии в контекст браузера.
func (w *cdpWorker) setCookies(ctx context.Context, cookie string) error {
	cookies := make([]map[string]any, 0, 24)
	exp := time.Now().Add(14 * 24 * time.Hour).Unix()
	for _, p := range strings.Split(cookie, ";") {
		p = strings.TrimSpace(p)
		i := strings.Index(p, "=")
		if i <= 0 {
			continue
		}
		name, val := p[:i], p[i+1:]
		if name == "" || val == "" {
			continue
		}
		cookies = append(cookies, map[string]any{
			"name":     name,
			"value":    val,
			"domain":   ".google.com",
			"path":     "/",
			"secure":   true,
			"httpOnly": httpOnlyCookieNames[name],
			"sameSite": "None",
			"expires":  exp,
		})
	}
	if len(cookies) == 0 {
		return errors.New("нет cookies для установки")
	}
	_, err := w.call(ctx, "Network.setCookies", map[string]any{"cookies": cookies})
	return err
}

// openNewChat открывает чистый чат Playground и ждёт готовности. При сбое
// загрузки (страница ошибки /520 или таймаут) делает одну повторную попытку.
func (w *cdpWorker) openNewChat(ctx context.Context) error {
	w.setLoadedModel("")
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := w.call(ctx, "Page.navigate", map[string]any{"url": aiStudioChatURL}); err != nil {
			return err
		}
		err := w.waitPageReady(ctx)
		if err == nil {
			return nil
		}
		lastErr = err
		if errors.Is(err, ErrNotLoggedIn) || ctx.Err() != nil {
			return err
		}
		// Страница ошибки AI Studio или таймаут — повторяем навигацию.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1200 * time.Millisecond):
		}
	}
	return lastErr
}

// waitPageReady ждёт появления поля ввода и проверяет вход в аккаунт.
func (w *cdpWorker) waitPageReady(ctx context.Context) error {
	deadline := time.Now().Add(pageReadyWait)
	var last pageState
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		raw, err := w.eval(ctx, `(() => {
			const ta = document.querySelector('textarea');
			const acc = document.querySelector('button.account-switcher-button');
			return JSON.stringify({ ta: !!ta, acc: !!acc, url: location.href });
		})()`)
		if err == nil {
			_ = json.Unmarshal([]byte(raw), &last)
			if strings.Contains(last.URL, "accounts.google.com") {
				// Google увёл на страницу входа — сессия недействительна.
				return ErrNotLoggedIn
			}
			if strings.Contains(last.URL, "/520") {
				// Страница ошибки AI Studio — повторяем навигацию.
				return errors.New("AI Studio вернул страницу ошибки 520")
			}
			if last.Textarea && last.Account {
				// Дадим Angular завершить первичную инициализацию.
				time.Sleep(600 * time.Millisecond)
				return nil
			}
		}
		if time.Now().After(deadline) {
			if last.Textarea && !last.Account {
				return ErrNotLoggedIn
			}
			return errors.New("AI Studio: страница Playground не загрузилась вовремя")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// sendPrompt вводит текст в поле Playground и нажимает Run.
func (w *cdpWorker) sendPrompt(ctx context.Context, prompt string) error {
	lit, _ := json.Marshal(prompt)
	js := fmt.Sprintf(`(() => {
		const ta = document.querySelector('textarea');
		if (!ta) return 'no-ta';
		ta.focus();
		const set = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set;
		set.call(ta, %s);
		ta.dispatchEvent(new Event('input', { bubbles: true }));
		return 'ok';
	})()`, string(lit))
	res, err := w.eval(ctx, js)
	if err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("%w: %s", ErrPromptFailed, res)
	}
	// Кнопка Run появляется после ввода текста.
	deadline := time.Now().Add(5 * time.Second)
	for {
		okRaw, e := w.eval(ctx, `!!document.querySelector('.ctrl-enter-submits')`)
		if e == nil && okRaw == "true" {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	clickRes, err := w.eval(ctx, `(() => { const b = document.querySelector('.ctrl-enter-submits'); if (!b) return 'no-btn'; b.click(); return 'ok'; })()`)
	if err != nil {
		return err
	}
	if clickRes == "ok" {
		return nil
	}
	// Фолбэк: Ctrl+Enter через реальный ввод CDP.
	if _, err := w.call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "rawKeyDown", "modifiers": 2, "key": "Enter", "code": "Enter",
		"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
	}); err != nil {
		return err
	}
	_, err = w.call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp", "modifiers": 2, "key": "Enter", "code": "Enter",
		"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
	})
	return err
}

// ---------- CDP RPC (воркер) ----------

// eval выполняет JS на странице вкладки и возвращает значение.
func (w *cdpWorker) eval(ctx context.Context, expr string) (string, error) {
	raw, err := w.call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if res.ExceptionDetails != nil {
		return "", errors.New("JS: " + res.ExceptionDetails.Text)
	}
	v := strings.TrimSpace(string(res.Result.Value))
	if v == "" || v == "null" {
		return "", nil
	}
	var s string
	if json.Unmarshal(res.Result.Value, &s) == nil {
		return s, nil
	}
	return v, nil
}

// errRPCTimeout — CDP-команда не ответила за отведённое время (вкладка зависла).
var errRPCTimeout = errors.New("CDP RPC timeout")

// call отправляет CDP-команду вкладке и ждёт ответа (не дольше 20 с).
func (w *cdpWorker) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if w.conn == nil {
		return nil, ErrBridgeDown
	}
	id := atomic.AddInt64(&w.rpcSeq, 1)
	ch := make(chan rpcReply, 1)
	w.rpcMu.Lock()
	if w.pending == nil {
		w.pending = make(map[int64]chan rpcReply)
	}
	w.pending[id] = ch
	w.rpcMu.Unlock()

	data, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		w.dropPending(id)
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	wctx, wcancel := context.WithTimeout(cctx, 15*time.Second)
	w.writeMu.Lock()
	werr := w.conn.Write(wctx, websocket.MessageText, data)
	w.writeMu.Unlock()
	wcancel()
	if werr != nil {
		w.dropPending(id)
		if ctx.Err() == nil {
			w.dead.Store(true)
		}
		return nil, werr
	}
	select {
	case <-cctx.Done():
		w.dropPending(id)
		if ctx.Err() == nil {
			// Вкладка не отвечает — помечаем воркер мёртвым, чтобы пул его заменил.
			w.dead.Store(true)
			return nil, errRPCTimeout
		}
		return nil, cctx.Err()
	case rep := <-ch:
		if rep.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, rep.Error.Message)
		}
		return rep.Result, nil
	}
}

func (w *cdpWorker) dropPending(id int64) {
	w.rpcMu.Lock()
	delete(w.pending, id)
	w.rpcMu.Unlock()
}

// readLoop читает CDP-сообщения воркера: ответы на команды и события Network.
func (b *Bridge) readLoop(w *cdpWorker) {
	defer w.dead.Store(true)
	for {
		_, data, err := w.conn.Read(context.Background())
		if err != nil {
			w.dead.Store(true)
			return
		}
		var env rpcEnvelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		if env.ID != 0 {
			w.rpcMu.Lock()
			ch := w.pending[env.ID]
			delete(w.pending, env.ID)
			w.rpcMu.Unlock()
			if ch != nil {
				select {
				case ch <- rpcReply{Result: env.Result, Error: env.Error}:
				default:
				}
			}
			continue
		}
		if env.Method != "" {
			w.onEvent(env.Method, env.Params)
		}
	}
}

// onEvent обрабатывает события Network, связанные с GenerateContent.
func (w *cdpWorker) onEvent(method string, params json.RawMessage) {
	switch method {
	case "Network.responseReceived":
		var p struct {
			RequestID string `json:"requestId"`
			Response  struct {
				URL    string `json:"url"`
				Status int    `json:"status"`
			} `json:"response"`
		}
		if json.Unmarshal(params, &p) != nil || p.RequestID == "" {
			return
		}
		if !strings.Contains(p.Response.URL, "MakerSuiteService/GenerateContent") {
			return
		}
		w.evMu.Lock()
		if w.gen == nil {
			w.gen = make(map[string]int)
		}
		w.gen[p.RequestID] = p.Response.Status
		w.evMu.Unlock()
	case "Network.loadingFinished":
		var p struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		w.evMu.Lock()
		status, ok := w.gen[p.RequestID]
		w.evMu.Unlock()
		if ok {
			go w.collectGenerateBody(p.RequestID, status)
		}
	case "Network.loadingFailed":
		var p struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		w.evMu.Lock()
		_, ok := w.gen[p.RequestID]
		w.evMu.Unlock()
		if ok {
			w.deliverGen(genEvent{err: fmt.Errorf("AI Studio: сеть браузера: %s", p.ErrorText)})
		}
	}
}

// collectGenerateBody забирает тело ответа GenerateContent и передаёт
// результат в текущий ожидающий Chat на этой вкладке.
func (w *cdpWorker) collectGenerateBody(requestID string, status int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := w.call(ctx, "Network.getResponseBody", map[string]any{"requestId": requestID})
	if err != nil {
		// У стриминговых ответов тело может быть недоступно — для 200 просто
		// ждём следующий ответ; для ошибочных статусов сообщаем статус.
		if status != http.StatusOK {
			w.deliverGen(genEvent{status: status})
		}
		return
	}
	var body struct {
		Body          string `json:"body"`
		Base64Encoded bool   `json:"base64Encoded"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return
	}
	if status != http.StatusOK {
		_, msg := ExtractRPCError([]byte(body.Body))
		if msg == "" {
			msg = strings.TrimSpace(body.Body)
			if len(msg) > 200 {
				msg = msg[:200]
			}
		}
		w.deliverGen(genEvent{status: status, message: msg})
		return
	}
	txt, perr := ExtractGenerateText([]byte(body.Body))
	if perr == nil && txt != "" {
		w.deliverGen(genEvent{status: http.StatusOK, text: txt})
	}
}

func (w *cdpWorker) deliverGen(ev genEvent) {
	w.evMu.Lock()
	waiter := w.waiter
	w.evMu.Unlock()
	if waiter == nil {
		return
	}
	select {
	case waiter.ch <- ev:
	default:
	}
}

func (w *cdpWorker) setWaiter(waiter *genWaiter) {
	w.evMu.Lock()
	w.waiter = waiter
	w.evMu.Unlock()
}

func (w *cdpWorker) resetGen() {
	w.evMu.Lock()
	w.gen = make(map[string]int)
	w.evMu.Unlock()
}

// ---------- вспомогательное ----------

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func waitHTTP(ctx context.Context, url string, timeout time.Duration) error {
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(timeout)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err == nil {
			resp, rerr := client.Do(req)
			if rerr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return errors.New("таймаут ожидания DevTools")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// newPageTarget создаёт вкладку Chrome и возвращает её CDP WebSocket URL.
func newPageTarget(ctx context.Context, base string) (string, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, base+"/json/new?about:blank", bytes.NewReader(nil))
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("создание вкладки Chrome: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("создание вкладки Chrome: HTTP %d", resp.StatusCode)
	}
	var tab struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tab); err != nil {
		return "", err
	}
	if tab.WS == "" {
		return "", errors.New("Chrome не вернул webSocketDebuggerUrl вкладки")
	}
	return tab.WS, nil
}
