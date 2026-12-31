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
	chatTimeout     = 150 * time.Second
	pageReadyWait   = 35 * time.Second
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
// промпты в Playground AI Studio, перехватывая ответ GenerateContent.
type Bridge struct {
	cfg BridgeConfig
	log *slog.Logger

	// mu сериализует Chat и жизненный цикл соединения.
	mu sync.Mutex

	chromePath string
	userDir    string
	cmd        *exec.Cmd
	port       int
	conn       *websocket.Conn

	writeMu sync.Mutex
	rpcMu   sync.Mutex
	rpcSeq  int64
	pending map[int64]chan rpcReply

	evMu   sync.Mutex
	gen    map[string]int
	waiter *genWaiter

	appliedCookie string
	appliedModel  string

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

// NewBridge создаёт мост (браузер запускается лениво при первом Chat).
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
		pending:    make(map[int64]chan rpcReply),
		gen:        make(map[string]int),
	}
	b.lastErr.Store("")
	return b
}

// Running сообщает, запущен ли браузер и живо ли CDP-соединение.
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

// Stop закрывает соединение и завершает процесс Chrome (идемпотентно).
func (b *Bridge) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
}

func (b *Bridge) stopLocked() {
	if b.conn != nil {
		_ = b.conn.Close(websocket.StatusNormalClosure, "bye")
		b.conn = nil
	}
	if b.cmd != nil && b.cmd.Process != nil {
		killProcessTree(b.cmd.Process.Pid)
		b.cmd = nil
		_ = os.Remove(b.pidFile())
	}
	b.running.Store(false)
	b.loggedIn.Store(false)
	b.appliedCookie = ""
	b.appliedModel = ""
}

// pidFile — файл с PID браузера моста (для очистки осиротевшего Chrome).
func (b *Bridge) pidFile() string {
	return filepath.Join(filepath.Dir(b.userDir), "aistudio-bridge.pid")
}

// EnsureRunning поднимает браузер (если нужно), открывает Playground AI Studio
// с сессией из профиля моста или с переданными cookies и проверяет вход.
func (b *Bridge) EnsureRunning(ctx context.Context, cookie string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.ensureReadyLocked(ctx, cookie); err != nil {
		b.setErr(err)
		return err
	}
	b.setErr(nil)
	return nil
}

// ensureReadyLocked гарантирует живой CDP и загруженный Playground AI Studio
// с активной веб-сессией. Сначала пробует cookies, уже сохранённые в профиле
// моста (Google сам их ротирует), и только при неудаче инжектит переданную
// строку cookie. После успеха экспортирует свежие cookies наружу.
func (b *Bridge) ensureReadyLocked(ctx context.Context, cookie string) error {
	if err := b.ensureConnLocked(ctx); err != nil {
		return err
	}
	if b.appliedCookie != "" && b.appliedCookie != cookie {
		// Пользователь прислал новые cookies — переинжектим.
		if err := b.setCookiesLocked(ctx, cookie); err != nil {
			return err
		}
		b.appliedCookie = cookie
		b.appliedModel = ""
	}
	err := b.openNewChatLocked(ctx)
	if err == nil {
		b.exportFreshCookies(ctx)
		return nil
	}
	if errors.Is(err, ErrNotLoggedIn) && cookie != "" && b.appliedCookie != cookie {
		if serr := b.setCookiesLocked(ctx, cookie); serr != nil {
			return serr
		}
		b.appliedCookie = cookie
		b.appliedModel = ""
		if err2 := b.openNewChatLocked(ctx); err2 != nil {
			return err2
		}
		b.exportFreshCookies(ctx)
		return nil
	}
	return err
}

// exportFreshCookies забирает актуальные cookies веб-сессии из браузера моста
// и отдаёт их в OnFreshCookies (сохранение в хранилище OCPool).
func (b *Bridge) exportFreshCookies(ctx context.Context) {
	if b.cfg.OnFreshCookies == nil {
		return
	}
	raw, err := b.call(ctx, "Network.getAllCookies", map[string]any{})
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

// ensureConnLocked поднимает Chrome и CDP-соединение, если их ещё нет.
func (b *Bridge) ensureConnLocked(ctx context.Context) error {
	if b.conn != nil && b.cmd != nil && b.cmd.Process != nil && b.running.Load() {
		return nil
	}
	if b.conn != nil || b.cmd != nil {
		// Соединение/процесс умерли — перезапускаем чисто.
		b.stopLocked()
	}
	if b.chromePath == "" {
		b.chromePath = FindChrome()
	}
	if b.chromePath == "" {
		return ErrNoChrome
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
	wsURL, err := newPageTarget(ctx, base)
	if err != nil {
		b.stopLocked()
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	conn, _, derr := websocket.Dial(dctx, wsURL, nil)
	cancel()
	if derr != nil {
		b.stopLocked()
		return fmt.Errorf("CDP websocket: %w", derr)
	}
	b.conn = conn
	conn.SetReadLimit(32 << 20)
	b.rpcMu.Lock()
	b.pending = make(map[int64]chan rpcReply)
	b.rpcMu.Unlock()
	go b.readLoop(conn)
	b.running.Store(true)
	minimizeProcessWindows(cmd.Process.Pid)

	for _, m := range []string{"Network.enable", "Page.enable"} {
		if _, err := b.call(ctx, m, map[string]any{}); err != nil {
			b.stopLocked()
			return err
		}
	}
	return nil
}

// setCookiesLocked инжектит cookies веб-сессии в отдельный профиль Chrome.
func (b *Bridge) setCookiesLocked(ctx context.Context, cookie string) error {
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
	_, err := b.call(ctx, "Network.setCookies", map[string]any{"cookies": cookies})
	return err
}

// Chat отправляет prompt в Playground AI Studio под моделью model и
// возвращает текст ответа.
func (b *Bridge) Chat(ctx context.Context, cookie, model, prompt string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := b.ensureReadyLocked(ctx, cookie); err != nil {
		b.setErr(err)
		return "", err
	}
	if err := b.ensureModelLocked(ctx, model); err != nil {
		b.setErr(err)
		return "", err
	}
	b.resetGen()

	w := &genWaiter{ch: make(chan genEvent, 8)}
	b.setWaiter(w)
	defer b.setWaiter(nil)

	if err := b.sendPromptLocked(ctx, prompt); err != nil {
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
			err := ErrChatTimeout
			b.setErr(err)
			return "", err
		case ev := <-w.ch:
			if ev.err != nil {
				b.setErr(ev.err)
				return "", ev.err
			}
			if ev.status == http.StatusOK {
				if ev.text != "" {
					b.setErr(nil)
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

// openNewChatLocked открывает чистый чат Playground и ждёт готовности.
func (b *Bridge) openNewChatLocked(ctx context.Context) error {
	if _, err := b.call(ctx, "Page.navigate", map[string]any{"url": aiStudioChatURL}); err != nil {
		return err
	}
	return b.waitPageReadyLocked(ctx)
}

type pageState struct {
	Textarea bool   `json:"ta"`
	Account  bool   `json:"acc"`
	URL      string `json:"url"`
}

// waitPageReadyLocked ждёт появления поля ввода и проверяет вход в аккаунт.
func (b *Bridge) waitPageReadyLocked(ctx context.Context) error {
	deadline := time.Now().Add(pageReadyWait)
	var last pageState
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		raw, err := b.eval(ctx, `(() => {
			const ta = document.querySelector('textarea');
			const acc = document.querySelector('button.account-switcher-button');
			return JSON.stringify({ ta: !!ta, acc: !!acc, url: location.href });
		})()`)
		if err == nil {
			_ = json.Unmarshal([]byte(raw), &last)
			if strings.Contains(last.URL, "accounts.google.com") {
				// Google увёл на страницу входа — сессия недействительна.
				b.loggedIn.Store(false)
				return ErrNotLoggedIn
			}
			if last.Textarea && last.Account {
				b.loggedIn.Store(true)
				// Дадим Angular завершить первичную инициализацию.
				time.Sleep(600 * time.Millisecond)
				return nil
			}
		}
		if time.Now().After(deadline) {
			if last.Textarea && !last.Account {
				b.loggedIn.Store(false)
				return ErrNotLoggedIn
			}
			b.loggedIn.Store(false)
			return errors.New("AI Studio: страница Playground не загрузилась вовремя")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// ensureModelLocked выставляет модель Playground через localStorage
// (aiStudioUserPreference.promptModel) и перезагружает страницу при смене.
func (b *Bridge) ensureModelLocked(ctx context.Context, model string) error {
	want := "models/" + strings.TrimPrefix(model, "models/")
	if b.appliedModel == want {
		return nil
	}
	js := fmt.Sprintf(`(() => {
		const KEY = 'aiStudioUserPreference';
		let p = {};
		try { p = JSON.parse(localStorage.getItem(KEY) || '{}') || {}; } catch (e) { p = {}; }
		if (p.promptModel === %q) return 'same';
		p.promptModel = %q;
		localStorage.setItem(KEY, JSON.stringify(p));
		return 'changed';
	})()`, want, want)
	res, err := b.eval(ctx, js)
	if err != nil {
		return err
	}
	if res == "changed" {
		if _, err := b.call(ctx, "Page.navigate", map[string]any{"url": aiStudioChatURL}); err != nil {
			return err
		}
		if err := b.waitPageReadyLocked(ctx); err != nil {
			return err
		}
	}
	b.appliedModel = want
	return nil
}

// sendPromptLocked вводит текст в поле Playground и нажимает Run.
func (b *Bridge) sendPromptLocked(ctx context.Context, prompt string) error {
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
	res, err := b.eval(ctx, js)
	if err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("%w: %s", ErrPromptFailed, res)
	}
	// Кнопка Run появляется после ввода текста.
	deadline := time.Now().Add(5 * time.Second)
	for {
		okRaw, e := b.eval(ctx, `!!document.querySelector('.ctrl-enter-submits')`)
		if e == nil && okRaw == "true" {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	clickRes, err := b.eval(ctx, `(() => { const b = document.querySelector('.ctrl-enter-submits'); if (!b) return 'no-btn'; b.click(); return 'ok'; })()`)
	if err != nil {
		return err
	}
	if clickRes == "ok" {
		return nil
	}
	// Фолбэк: Ctrl+Enter через реальный ввод CDP.
	if _, err := b.call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "rawKeyDown", "modifiers": 2, "key": "Enter", "code": "Enter",
		"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
	}); err != nil {
		return err
	}
	_, err = b.call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp", "modifiers": 2, "key": "Enter", "code": "Enter",
		"windowsVirtualKeyCode": 13, "nativeVirtualKeyCode": 13,
	})
	if err != nil {
		return err
	}
	return nil
}

// ---------- CDP RPC ----------

// eval выполняет JS на странице и возвращает сериализованный результат.
func (b *Bridge) eval(ctx context.Context, expr string) (string, error) {
	raw, err := b.call(ctx, "Runtime.evaluate", map[string]any{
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
	// Строковые результаты приходят в кавычках JSON.
	var s string
	if json.Unmarshal(res.Result.Value, &s) == nil {
		return s, nil
	}
	return v, nil
}

// call отправляет CDP-команду и ждёт ответа.
func (b *Bridge) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	conn := b.conn
	if conn == nil {
		return nil, ErrBridgeDown
	}
	id := atomic.AddInt64(&b.rpcSeq, 1)
	ch := make(chan rpcReply, 1)
	b.rpcMu.Lock()
	if b.pending == nil {
		b.pending = make(map[int64]chan rpcReply)
	}
	b.pending[id] = ch
	b.rpcMu.Unlock()

	data, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		b.dropPending(id)
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	b.writeMu.Lock()
	werr := conn.Write(wctx, websocket.MessageText, data)
	b.writeMu.Unlock()
	if werr != nil {
		b.dropPending(id)
		return nil, werr
	}
	select {
	case <-ctx.Done():
		b.dropPending(id)
		return nil, ctx.Err()
	case rep := <-ch:
		if rep.Error != nil {
			return nil, fmt.Errorf("%s: %s", method, rep.Error.Message)
		}
		return rep.Result, nil
	}
}

func (b *Bridge) dropPending(id int64) {
	b.rpcMu.Lock()
	delete(b.pending, id)
	b.rpcMu.Unlock()
}

// readLoop читает CDP-сообщения: ответы на команды и события Network.
func (b *Bridge) readLoop(conn *websocket.Conn) {
	for {
		_, data, err := conn.Read(context.Background())
		if err != nil {
			b.running.Store(false)
			if b.conn == conn {
				if st := websocket.CloseStatus(err); st != -1 {
					b.setErr(fmt.Errorf("CDP-соединение закрыто: %v", st))
				} else {
					b.setErr(fmt.Errorf("CDP-соединение разорвано: %w", err))
				}
			}
			return
		}
		var env rpcEnvelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		if env.ID != 0 {
			b.rpcMu.Lock()
			ch := b.pending[env.ID]
			delete(b.pending, env.ID)
			b.rpcMu.Unlock()
			if ch != nil {
				select {
				case ch <- rpcReply{Result: env.Result, Error: env.Error}:
				default:
				}
			}
			continue
		}
		if env.Method != "" {
			b.onEvent(env.Method, env.Params)
		}
	}
}

// onEvent обрабатывает события Network, связанные с GenerateContent.
func (b *Bridge) onEvent(method string, params json.RawMessage) {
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
		b.evMu.Lock()
		if b.gen == nil {
			b.gen = make(map[string]int)
		}
		b.gen[p.RequestID] = p.Response.Status
		b.evMu.Unlock()
	case "Network.loadingFinished":
		var p struct {
			RequestID string `json:"requestId"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		b.evMu.Lock()
		status, ok := b.gen[p.RequestID]
		b.evMu.Unlock()
		if ok {
			go b.collectGenerateBody(p.RequestID, status)
		}
	case "Network.loadingFailed":
		var p struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
		}
		if json.Unmarshal(params, &p) != nil {
			return
		}
		b.evMu.Lock()
		_, ok := b.gen[p.RequestID]
		b.evMu.Unlock()
		if ok {
			b.deliverGen(genEvent{err: fmt.Errorf("AI Studio: сеть браузера: %s", p.ErrorText)})
		}
	}
}

// collectGenerateBody забирает тело ответа GenerateContent и передаёт
// результат в текущий ожидающий Chat.
func (b *Bridge) collectGenerateBody(requestID string, status int) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := b.call(ctx, "Network.getResponseBody", map[string]any{"requestId": requestID})
	if err != nil {
		// У стриминговых ответов тело может быть недоступно — для 200 просто
		// ждём следующий ответ; для ошибочных статусов сообщаем статус.
		if status != http.StatusOK {
			b.deliverGen(genEvent{status: status})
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
		b.deliverGen(genEvent{status: status, message: msg})
		return
	}
	txt, perr := ExtractGenerateText([]byte(body.Body))
	if perr == nil && txt != "" {
		b.deliverGen(genEvent{status: http.StatusOK, text: txt})
	}
}

func (b *Bridge) deliverGen(ev genEvent) {
	b.evMu.Lock()
	w := b.waiter
	b.evMu.Unlock()
	if w == nil {
		return
	}
	select {
	case w.ch <- ev:
	default:
	}
}

func (b *Bridge) setWaiter(w *genWaiter) {
	b.evMu.Lock()
	b.waiter = w
	b.evMu.Unlock()
}

func (b *Bridge) resetGen() {
	b.evMu.Lock()
	b.gen = make(map[string]int)
	b.evMu.Unlock()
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
