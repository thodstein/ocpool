// Package config отвечает за пути, режим портативности и базовые константы OCPool.
//
// Режимы хранения данных:
//   - Портативный: рядом с ocpool.exe (пустой файл portable.flag или флаг --portable);
//   - Обычный: %LOCALAPPDATA%\OCPool (Windows) либо ~/.local/share/OCPool (прочие ОС);
//   - Принудительный: переменная окружения OCPOOL_DATA_DIR (используется тестами).
package config

import (
	"os"
	"path/filepath"
	"runtime"
)

const (
	// AppName — короткое имя приложения для путей и реестра.
	AppName = "OCPool"
	// AppID — идентификатор для Named Mutex, реестра и т.п.
	AppID = "OCPool"
	// DefaultPort — порт Web UI и локального прокси по умолчанию (ТЗ: 18080).
	DefaultPort = 18080
	// DefaultHost — адрес биндинга (строго loopback, ТЗ п.40).
	DefaultHost = "127.0.0.1"
	// ConfigDirName — имя каталога в LOCALAPPDATA.
	ConfigDirName = "OCPool"
	// DBFileName — файл SQLite.
	DBFileName = "ocpool.db"
	// MasterKeyFileName — зашифрованный мастер-ключ.
	MasterKeyFileName = "master.key.dpapi"
	// RuntimeFileName — рантайм-снапшот (фактический порт и пр.).
	RuntimeFileName = "runtime.json"
	// PortableFlag — файл-маркер портативного режима рядом с exe.
	PortableFlag = "portable.flag"
)

// Paths содержит все используемые пути файловой системы.
type Paths struct {
	// ExePath — полный путь к текущему исполняемому файлу.
	ExePath string
	// ExeDir — каталог исполняемого файла.
	ExeDir string
	// Portable — активен ли портативный режим.
	Portable bool
	// DataDir — корень данных (data/ в портативном режиме либо каталог приложения).
	DataDir string
	// BinDir — каталог sidecar-ядер sing-box.
	BinDir string
	// LogsDir — каталог ротируемых логов.
	LogsDir string
	// BackupDir — каталог резервных копий конфигов OpenCode и бэкапов.
	BackupDir string
	// DBPath — путь к SQLite.
	DBPath string
	// MasterKeyPath — путь к мастер-ключу.
	MasterKeyPath string
	// RuntimePath — путь к runtime.json.
	RuntimePath string
	// LogFilePath — основной файл лога.
	LogFilePath string
}

// Options — параметры определения путей.
type Options struct {
	// PortableFlag задан через CLI (--portable).
	PortableFlag bool
	// DataDirOverride — принудительный каталог данных (флаг --data-dir).
	DataDirOverride string
}

// DefaultPaths вычисляет пути по умолчанию и создаёт каталоги данных.
func DefaultPaths(opts Options) (*Paths, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		// EvalSymlinks может не работать для удалённого после самообновления exe —
		// в этом случае используем исходный путь.
		if exe == "" {
			return nil, err
		}
	}
	exeDir := filepath.Dir(exe)

	portable := opts.PortableFlag
	if !portable {
		if _, err := os.Stat(filepath.Join(exeDir, PortableFlag)); err == nil {
			portable = true
		}
	}

	var dataDir string
	switch {
	case opts.DataDirOverride != "":
		dataDir = opts.DataDirOverride
	case os.Getenv("OCPOOL_DATA_DIR") != "":
		dataDir = os.Getenv("OCPOOL_DATA_DIR")
	case portable:
		dataDir = filepath.Join(exeDir, "data")
	default:
		dataDir = defaultUserDataDir()
	}

	p := &Paths{
		ExePath:       exe,
		ExeDir:        exeDir,
		Portable:      portable,
		DataDir:       dataDir,
		BinDir:        filepath.Join(dataDir, "bin"),
		LogsDir:       filepath.Join(dataDir, "logs"),
		BackupDir:     filepath.Join(dataDir, "backups"),
		DBPath:        filepath.Join(dataDir, DBFileName),
		MasterKeyPath: filepath.Join(dataDir, MasterKeyFileName),
		RuntimePath:   filepath.Join(dataDir, RuntimeFileName),
		LogFilePath:   filepath.Join(dataDir, "logs", "ocpool.log"),
	}
	if err := p.Ensure(); err != nil {
		return nil, err
	}
	return p, nil
}

// Ensure создаёт все рабочие каталоги с правами только для владельца.
func (p *Paths) Ensure() error {
	dirs := []string{p.DataDir, p.BinDir, p.LogsDir, p.BackupDir}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// defaultUserDataDir возвращает стандартный каталог данных ОС.
func defaultUserDataDir() string {
	if runtime.GOOS == "windows" {
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, ConfigDirName)
		}
		if up := os.Getenv("USERPROFILE"); up != "" {
			return filepath.Join(up, "AppData", "Local", ConfigDirName)
		}
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, ConfigDirName)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".local", "share", ConfigDirName)
	}
	return filepath.Join(os.TempDir(), ConfigDirName)
}

// Upstream-адреса встроенного фри-пула.
const (
	// LegacyZenBaseURL — прежний Zen-эндпоинт «свободных» моделей. С API-ключами
	// он не работает: на любую -free модель отвечает 429 FreeUsageLimitError.
	// Оставлен только для миграции старых баз.
	LegacyZenBaseURL = "https://opencode.ai/zen/v1"
	// FreePoolBaseURL — рабочий эндпоинт бесплатных моделей OpenCode Go
	// (каталог OpenCode 2.3.x: бесплатные модели *-free со стоимостью 0,
	// не расходуют квоту подписки и доступны с API-ключом).
	FreePoolBaseURL = "https://opencode.ai/inference/go/openai/v1"
)

// PoolSeed — преднастроенный пул из коробки (ТЗ п.4.1).
type PoolSeed struct {
	ID           string
	Name         string
	UpstreamBase string
	ProviderID   string
	Canonical    string
	Strategy     string
	DefaultPool  bool
	DualAuth     bool
	// FreeOnly — пул пропускает только бесплатные модели (…-free) и отклоняет платные.
	FreeOnly bool
}

// SeedPools возвращает два встроенных пула: go и zen.
// Пул по умолчанию — zen: бесплатные модели по кругу (strict_round_robin).
func SeedPools() []PoolSeed {
	return []PoolSeed{
		{
			ID:           "go",
			Name:         "OpenCode Go",
			UpstreamBase: "https://opencode.ai/zen/go/v1",
			ProviderID:   "opencode-free-pool",
			Canonical:    "opencode-go",
			Strategy:     "burst_sticky",
			DefaultPool:  false,
			DualAuth:     true,
		},
		{
			ID:           "zen",
			Name:         "OpenCode Zen Free",
			UpstreamBase: FreePoolBaseURL,
			ProviderID:   "opencode-free-pool-zen",
			Canonical:    "opencode",
			Strategy:     "strict_round_robin",
			DefaultPool:  true,
			DualAuth:     true,
			FreeOnly:     true,
		},
	}
}

// FallbackGoBaseURL — альтернативный маршрут OpenCode Console (ТЗ п.12).
const FallbackGoBaseURL = "https://opencode.ai/inference/go/openai/v1"

// UpstreamHost — хост OpenCode, к которому идут запросы пула.
const UpstreamHost = "opencode.ai"

// DefaultUserAgent — валидный semver-профиль, если клиент не прислал корректный UA.
// ТЗ: сервер требует semver >= 1.17.0 / 2.x; fallback opencode/2.0.21.
const DefaultUserAgent = "opencode/2.0.21"

// MinSupportedOCVersion — минимальная принимаемая версия OpenCode в User-Agent.
const MinSupportedOCVersion = "1.17.0"
