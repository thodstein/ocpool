package singbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"ocpool/internal/events"
)

// NewManager создаёт менеджер. Каталоги BinDir/ConfigDir создаются лениво
// (и в конструкторе по возможности); отсутствие прав не является фатальным —
// ошибка всплывёт в EnsureCore/ApplyNodes/Start.
func NewManager(cfg ManagerConfig) *Manager {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = http.DefaultClient
	}
	flavor := canonicalFlavorOr(cfg.Flavor)
	m := &Manager{
		cfg:            cfg,
		flavor:         flavor,
		binaryOverride: strings.TrimSpace(cfg.BinaryPath),
		ports:          make(map[int]struct{}),
		execContext:    execCommandContext,
	}
	m.status = Status{
		Flavor:     flavor,
		ConfigPath: m.configFilePath(),
		BinaryPath: m.resolveBinaryPath(),
	}
	_ = m.ensureDirs()
	return m
}

// canonicalFlavorOr нормализует flavor, возвращая нормализованное значение
// для известных алиасов и исходную строку (в нижнем регистре) для неизвестных.
func canonicalFlavorOr(f string) string {
	if c, err := normalizeFlavor(f); err == nil {
		return c
	}
	return strings.ToLower(strings.TrimSpace(f))
}

// ---------------------------------------------------------------------------
// Пути и имена
// ---------------------------------------------------------------------------

func (m *Manager) binDir() string {
	if strings.TrimSpace(m.cfg.BinDir) != "" {
		return m.cfg.BinDir
	}
	return filepath.Join("data", "bin")
}

func (m *Manager) configDir() string {
	if strings.TrimSpace(m.cfg.ConfigDir) != "" {
		return m.cfg.ConfigDir
	}
	if strings.TrimSpace(m.cfg.BinDir) != "" {
		return filepath.Join(filepath.Dir(m.cfg.BinDir), "singbox")
	}
	return filepath.Join("data", "singbox")
}

func (m *Manager) configFilePath() string {
	return filepath.Join(m.configDir(), configFileName)
}

// coreBinaryName возвращает имя исполняемого файла для флейвора и ОС.
func coreBinaryName(flavor string) string {
	name := "sing-box"
	if flavor == FlavorLX {
		name = "sing-box-lx"
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func (m *Manager) managedBinaryPath(flavor string) string {
	return filepath.Join(m.binDir(), coreBinaryName(flavor))
}

func (m *Manager) currentFlavor() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.flavor
}

// resolveBinaryPath возвращает текущий путь к бинарнику без блокировки
// (используется в конструкторе и там, где блокировка уже взята).
func (m *Manager) resolveBinaryPath() string {
	if m.binaryOverride != "" {
		return m.binaryOverride
	}
	return m.managedBinaryPath(m.flavor)
}

func (m *Manager) resolveBinary() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolveBinaryPathLocked()
}

func (m *Manager) resolveBinaryPathLocked() string {
	if m.binaryOverride != "" {
		return m.binaryOverride
	}
	return m.managedBinaryPath(m.flavor)
}

func (m *Manager) ensureDirs() error {
	if err := os.MkdirAll(m.binDir(), 0o700); err != nil {
		return fmt.Errorf("singbox: создать BinDir %q: %w", m.binDir(), err)
	}
	if err := os.MkdirAll(m.configDir(), 0o700); err != nil {
		return fmt.Errorf("singbox: создать ConfigDir %q: %w", m.configDir(), err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Статус, настройки, события
// ---------------------------------------------------------------------------

// Status возвращает потокобезопасный снимок состояния.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.status
	s.Flavor = m.flavor
	// Актуализируем установленность ядра по наличию бинарника: Status вызывается
	// и до первого Start/EnsureCore (например, автозапуск при старте приложения).
	if bp := m.resolveBinaryPathLocked(); bp != "" {
		if st, err := os.Stat(bp); err == nil && !st.IsDir() {
			s.Installed = true
			if s.BinaryPath == "" {
				s.BinaryPath = bp
			}
		}
	}
	if m.run != nil && m.cmd != nil && m.cmd.Process != nil && m.status.Running {
		s.PID = m.cmd.Process.Pid
	}
	return s
}

// SetFlavor переключает флейвор (official|sing-box-lx).
func (m *Manager) SetFlavor(flavor string) {
	f := canonicalFlavorOr(flavor)
	m.mu.Lock()
	m.flavor = f
	m.status.Flavor = f
	if m.binaryOverride == "" {
		m.status.BinaryPath = m.managedBinaryPath(f)
	}
	m.mu.Unlock()
	m.emit()
}

// SetBinaryPath задаёт ручной путь к бинарнику (приоритетнее скачанного).
func (m *Manager) SetBinaryPath(p string) {
	p = strings.TrimSpace(p)
	m.mu.Lock()
	m.binaryOverride = p
	if p != "" {
		m.status.BinaryPath = p
	} else {
		m.status.BinaryPath = m.managedBinaryPath(m.flavor)
	}
	m.mu.Unlock()
	m.emit()
}

func (m *Manager) setLastError(format string, args ...any) {
	msg := truncateString(fmt.Sprintf(format, args...), 4000)
	m.mu.Lock()
	m.status.LastError = msg
	m.mu.Unlock()
}

// emit рассылает снимок статуса в колбэк и шину событий. Вызывается без мьютекса.
func (m *Manager) emit() {
	s := m.Status()
	if m.cfg.OnStatus != nil {
		m.cfg.OnStatus(s)
	}
	if m.cfg.Hub != nil {
		m.cfg.Hub.Publish(events.TypeSingbox, statusEventMap(s))
	}
}

func (m *Manager) publish(ev map[string]any) {
	if m.cfg.Hub != nil {
		m.cfg.Hub.Publish(events.TypeSingbox, ev)
	}
}

func statusEventMap(s Status) map[string]any {
	b, err := json.Marshal(s)
	if err != nil {
		return map[string]any{"event": "status", "running": s.Running, "flavor": s.Flavor}
	}
	var mp map[string]any
	if err := json.Unmarshal(b, &mp); err != nil || mp == nil {
		return map[string]any{"event": "status", "running": s.Running, "flavor": s.Flavor}
	}
	mp["event"] = "status"
	return mp
}

func truncateString(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// ---------------------------------------------------------------------------
// Порты
// ---------------------------------------------------------------------------

// AllocatePort возвращает свободный TCP-порт из диапазона 20801..20899,
// учитывая уже выданные менеджером порты и реальную занятость через net.Listen.
func (m *Manager) AllocatePort() (int, error) {
	m.portsMu.Lock()
	defer m.portsMu.Unlock()
	return m.allocatePortLocked()
}

func (m *Manager) allocatePortLocked() (int, error) {
	for p := DefaultPortStart; p <= DefaultPortEnd; p++ {
		if _, used := m.ports[p]; used {
			continue
		}
		if !tcpPortFree(p) {
			// Порт занят внешним процессом — запоминаем, чтобы не сканировать снова.
			m.ports[p] = struct{}{}
			continue
		}
		m.ports[p] = struct{}{}
		return p, nil
	}
	return 0, fmt.Errorf("singbox: нет свободного TCP-порта в диапазоне %d-%d", DefaultPortStart, DefaultPortEnd)
}

// reservePort помечает внешне заданный порт как занятый менеджером.
func (m *Manager) reservePort(p int) {
	if p <= 0 {
		return
	}
	m.portsMu.Lock()
	m.ports[p] = struct{}{}
	m.portsMu.Unlock()
}

func tcpPortFree(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// ---------------------------------------------------------------------------
// ApplyNodes
// ---------------------------------------------------------------------------

// ApplyNodes строит конфиг, атомарно пишет его в ConfigDir/config.json,
// проверяет через `sing-box check` и при запущенном менеджере делает hot reload.
// Каждой ноде без LocalPort выделяется порт из диапазона 20801..20899.
func (m *Manager) ApplyNodes(ctx context.Context, nodes []*Node) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("singbox: ApplyNodes отменён: %w", err)
	}
	if err := m.ensureDirs(); err != nil {
		return err
	}

	// Сначала резервируем явно заданные порты, чтобы аллокатор их не выдал.
	m.portsMu.Lock()
	m.ports = make(map[int]struct{})
	m.portsMu.Unlock()
	for _, n := range nodes {
		if n != nil && n.LocalPort > 0 {
			m.reservePort(n.LocalPort)
		}
	}
	// Затем выделяем недостающие.
	for i, n := range nodes {
		if n == nil {
			return fmt.Errorf("singbox: ApplyNodes: узел #%d равен nil", i)
		}
		if n.LocalPort <= 0 {
			p, err := m.AllocatePort()
			if err != nil {
				return err
			}
			n.LocalPort = p
		}
	}

	opts := ConfigOptions{
		Flavor:         m.currentFlavor(),
		MixedListen:    defaultListen,
		LogLevel:       defaultLogLevel,
		RecordFragment: m.cfg.RecordFragment,
	}
	data, err := BuildConfig(nodes, opts)
	if err != nil {
		m.setLastError("%s", err.Error())
		m.emit()
		return err
	}

	path := m.configFilePath()

	// Сохраняем предыдущий рабочий конфиг для отката, если новый не пройдёт check.
	var backup []byte
	if existing, rerr := os.ReadFile(path); rerr == nil {
		backup = existing
	}

	if err := atomicWriteFile(path, data, 0o600); err != nil {
		m.setLastError("запись конфига: %s", err.Error())
		m.emit()
		return err
	}

	if err := m.validateConfig(ctx, path); err != nil {
		// Откатываем диск к предыдущему валидному конфигу, чтобы следующий
		// Start не поднял невалидный файл.
		if backup != nil {
			_ = atomicWriteFile(path, backup, 0o600)
		} else {
			_ = os.Remove(path)
		}
		m.setLastError("%s", err.Error())
		m.emit()
		return err
	}

	m.mu.Lock()
	m.status.ConfigPath = path
	m.status.LastError = ""
	m.mu.Unlock()

	// Hot reload: перезапускаем процесс с новым конфигом, если он был запущен.
	if m.isRunning() {
		if err := m.Restart(ctx); err != nil {
			m.setLastError("hot reload: %s", err.Error())
			m.emit()
			return fmt.Errorf("singbox: конфиг сохранён и проверен, но hot reload не удался: %w", err)
		}
	}

	m.emit()
	m.publish(map[string]any{
		"event":       "config_applied",
		"config_path": path,
		"nodes":       len(nodes),
		"running":     m.isRunning(),
	})
	return nil
}

func (m *Manager) isRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.run != nil && m.status.Running
}

// validateConfig использует тестовый шов, если он задан, иначе — реальный check.
func (m *Manager) validateConfig(ctx context.Context, path string) error {
	if m.checkHook != nil {
		return m.checkHook(ctx, path)
	}
	return m.CheckConfig(ctx, path)
}

// ---------------------------------------------------------------------------
// Restart / Close
// ---------------------------------------------------------------------------

// Restart останавливает и снова запускает процесс с текущим config.json.
func (m *Manager) Restart(ctx context.Context) error {
	if err := m.Stop(); err != nil {
		return fmt.Errorf("singbox: restart (stop): %w", err)
	}
	return m.Start(ctx)
}

// Close полностью останавливает менеджер и освобождает ресурсы.
// Повторный Close безопасен и не возвращает ошибку.
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()

	err := m.Stop()

	m.portsMu.Lock()
	m.ports = make(map[int]struct{})
	m.portsMu.Unlock()

	m.emit()
	return err
}

// ---------------------------------------------------------------------------
// Вспомогательные файловые утилиты
// ---------------------------------------------------------------------------

// atomicWriteFile пишет данные во временный файл в том же каталоге и атомарно
// переименовывает его в целевой путь (без системного TEMP на C:).
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("создать каталог %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("создать временный файл: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("запись временного файла: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		// На Windows Chmod может быть ограничен — права каталога всё равно 0700.
		_ = err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("закрытие временного файла: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("атомарная замена %q: %w", path, err)
	}
	return nil
}
