// Package singbox реализует управление sidecar-процессом sing-box для OCPool:
// парсинг VPN-ссылок, генерацию конфигурации sing-box 1.14+ (включая форк
// sing-box-lx с AmneziaWG/xhttp/MASQUE), скачивание и проверку ядра, а также
// жизненный цикл процесса (watchdog, hot reload, Job Object на Windows).
//
// Пакет не импортирует код sing-box (GPLv3): он только генерирует JSON-конфиг
// и управляет внешним бинарником через os/exec.
package singbox

import (
	"context"
	"net/http"
	"os/exec"
	"sync"
	"time"

	"ocpool/internal/events"
)

// Версии с пиннингом (ТЗ: не latest).
const (
	OfficialVersion  = "1.14.12"       // тег релиза v1.14.12, ассет sing-box-1.14.12-windows-amd64.zip
	LXVersion        = "1.14.12-lx.65" // тег v1.14.12-lx.65, ассет sing-box-1.14.12-lx.65-windows-amd64.zip
	DefaultPortStart = 20801
	DefaultPortEnd   = 20899
)

// Имена флейворов (значения ConfigOptions.Flavor и ManagerConfig.Flavor).
const (
	FlavorOfficial = "official"
	FlavorLX       = "sing-box-lx"
)

// Имена файлов и значения по умолчанию для менеджера.
const (
	configFileName  = "config.json"
	defaultListen   = "127.0.0.1"
	defaultLogLevel = "warn"

	// livenessInterval — частота проверки живости процесса watchdog'ом.
	livenessInterval = 5 * time.Second
	// stableUptime — после стольких секунд успешной работы счётчик рестартов сбрасывается.
	stableUptime = 60 * time.Second
	// maxConsecutiveRestarts — разумный предел последовательных неудачных перезапусков.
	maxConsecutiveRestarts = 10
	// maxLogTail — сколько байт вывода процесса хранить для LastError.
	maxLogTail = 64 * 1024
	// stopWaitTimeout — максимальное время ожидания завершения watchdog при Stop.
	stopWaitTimeout = 5 * time.Second
)

// Node — нормализованная VPN-ссылка.
type Node struct {
	Raw      string `json:"raw"`
	Protocol string `json:"protocol"` // vless|vmess|trojan|ss|hy2|tuic|wg|awg|masque
	Tag      string `json:"tag"`
	Server   string `json:"server"`
	Port     int    `json:"port"`
	// LocalPort — порт локального mixed-inbound, выделенный менеджером.
	LocalPort int `json:"local_port"`

	// Универсальные поля (заполняются по протоколу).
	UUID     string
	Password string
	Method   string // ss encryption / vmess cipher
	Username string

	// TLS / Reality.
	TLS         bool
	SNI         string
	Insecure    bool
	ALPN        []string
	Fingerprint string // uTLS: chrome/firefox/safari
	Reality     *RealitySettings

	// Транспорт.
	Network     string // tcp|ws|grpc|xhttp|httpupgrade
	Host        string
	Path        string
	GRPCService string

	// WG / AWG.
	PrivateKey   string
	PublicKey    string // public key пира
	PreSharedKey string
	LocalAddress []string
	Reserved     []int

	// AWG 3.x.
	AWG *AWGParams

	// Доп. параметры, которые не легли в поля.
	Extra map[string]string
}

// RealitySettings — параметры VLESS Reality.
type RealitySettings struct {
	Enabled   bool
	PublicKey string
	ShortID   string
	SpiderX   string
}

// AWGParams — AmneziaWG-обфускация (совпадает с полями jc..i5 схемы sing-box-lx).
type AWGParams struct {
	JC   int    `json:"jc"`
	JMin int    `json:"jmin"`
	JMax int    `json:"jmax"`
	S1   int    `json:"s1"`
	S2   int    `json:"s2"`
	H1   string `json:"h1"`
	H2   string `json:"h2"`
	H3   string `json:"h3"`
	H4   string `json:"h4"`
	I1   string `json:"i1,omitempty"`
	I2   string `json:"i2,omitempty"`
	I3   string `json:"i3,omitempty"`
	I4   string `json:"i4,omitempty"`
	I5   string `json:"i5,omitempty"`
}

// ConfigOptions — параметры генерации конфига.
type ConfigOptions struct {
	Flavor         string // "official" или "sing-box-lx"
	MixedListen    string // обычно "127.0.0.1"
	LogLevel       string // "warn" по умолчанию
	RecordFragment bool   // для vless reality добавляется record_fragment (lx-специфичная опция)
}

// Status — снимок состояния менеджера.
type Status struct {
	Installed  bool   `json:"installed"`
	Running    bool   `json:"running"`
	Flavor     string `json:"flavor"`
	Version    string `json:"version"`
	BinaryPath string `json:"binary_path,omitempty"`
	ConfigPath string `json:"config_path,omitempty"`
	PID        int    `json:"pid,omitempty"`
	LastError  string `json:"last_error,omitempty"`
	Restarts   int64  `json:"restarts"`
}

// ManagerConfig — конфигурация Manager.
type ManagerConfig struct {
	BinDir     string       // data/bin
	ConfigDir  string       // data/singbox (создаётся)
	Flavor     string       // official|sing-box-lx
	BinaryPath string       // ручной путь к exe (приоритетнее скачанного)
	Hub        *events.Hub  // может быть nil; события типа events.TypeSingbox
	OnStatus   func(Status) // может быть nil
	HTTPClient *http.Client // может быть nil (тогда http.DefaultClient)

	// RecordFragment включает одноимённую TLS-опцию для reality-нод (sing-box-lx).
	RecordFragment bool
}

// Manager управляет жизненным циклом одного процесса sing-box.
//
// Все методы потокобезопасны. Watchdog перезапускает неожиданно упавший процесс;
// Stop полностью останавливает watchdog и процесс и закрывает Job Object.
type Manager struct {
	cfg ManagerConfig

	mu             sync.Mutex
	flavor         string
	binaryOverride string
	status         Status
	run            *runHandle
	cmd            *exec.Cmd
	cmdLog         *tailBuffer
	closed         bool

	portsMu sync.Mutex
	ports   map[int]struct{}

	// wg отслеживает горутину watchdog, чтобы после Stop не оставалось горутин.
	wg sync.WaitGroup

	// execContext — фабрика команд; вынесена в поле для детерминированных тестов.
	execContext func(ctx context.Context, name string, args ...string) *exec.Cmd
	// checkHook — тестовый шов для подмены проверки конфига (в проде nil).
	checkHook func(ctx context.Context, configPath string) error
}

// runHandle — ресурсы одного "поколения" запуска (один Start до Stop/Restart).
// Внутри поколения watchdog может перезапускать процесс несколько раз.
type runHandle struct {
	ctx    context.Context
	cancel context.CancelFunc

	job     jobHandle
	jobOnce sync.Once
	doneCh  chan struct{}
}

// closeJob идемпотентно закрывает Job Object поколения.
func (r *runHandle) closeJob() {
	if r == nil {
		return
	}
	r.jobOnce.Do(func() { closeJobHandle(r.job) })
}
