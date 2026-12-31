// Package opencode реализует автоинтеграцию OCPool с конфигурацией OpenCode:
// поиск opencode.json/opencode.jsonc, неразрушающий JSONC-патчинг через
// tidwall/sjson, бэкапы с ротацией, diff-превью, откат и детекцию дрейфа моделей.
//
// Главный инвариант: изменяется ТОЛЬКО ветка кастомного провайдера
// opencode-free-pool. Встроенные провайдеры opencode/opencode-go, auth.json
// и переменные окружения никогда не трогаются.
package opencode

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
)

// ProviderID — идентификатор изолированного кастомного провайдера.
const ProviderID = "opencode-free-pool"

// FileFormat — формат файла конфигурации.
type FileFormat string

const (
	FormatJSON  FileFormat = "json"
	FormatJSONC FileFormat = "jsonc"
)

// ConfigFile — обнаруженный файл конфигурации.
type ConfigFile struct {
	Path        string     `json:"path"`
	Format      FileFormat `json:"format"`
	Exists      bool       `json:"exists"`
	Version     int        `json:"version"`
	Writable    bool       `json:"writable"`
	Size        int64      `json:"size"`
	ModTime     time.Time  `json:"mod_time"`
	BackupCount int        `json:"backup_count"`
}

// BackupInfo — информация о резервной копии.
type BackupInfo struct {
	Path string    `json:"path"`
	Time time.Time `json:"time"`
	Size int64     `json:"size"`
}

// DetectResult — результат поиска конфигов.
type DetectResult struct {
	Files           []ConfigFile `json:"files"`
	ConfigDirEnv    string       `json:"config_dir_env"`
	ConfigDirEnvSet bool         `json:"config_dir_env_set"`
	RecommendedPath string       `json:"recommended_path"`
}

// configDirCandidates возвращает приоритетный список каталогов конфигурации.
func configDirCandidates() []string {
	var dirs []string
	if env := os.Getenv("OPENCODE_CONFIG_DIR"); strings.TrimSpace(env) != "" {
		dirs = append(dirs, strings.TrimSpace(env))
	}
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		dirs = append(dirs, filepath.Join(home, ".config", "opencode"))
	}
	if appdata := os.Getenv("APPDATA"); appdata != "" {
		dirs = append(dirs, filepath.Join(appdata, "opencode"))
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		dirs = append(dirs, filepath.Join(local, "opencode"))
	}
	return dirs
}

// DefaultConfigPath возвращает путь для создания конфига по умолчанию
// (%USERPROFILE%\.config\opencode\opencode.jsonc).
func DefaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "opencode.jsonc"
	}
	return filepath.Join(home, ".config", "opencode", "opencode.jsonc")
}

// Detect ищет конфиги OpenCode в приоритетном порядке (ТЗ п.35).
// extraPaths — дополнительные файлы (проектные конфиги), добавленные вручную.
func Detect(extraPaths []string) (*DetectResult, error) {
	res := &DetectResult{}
	if env := os.Getenv("OPENCODE_CONFIG_DIR"); strings.TrimSpace(env) != "" {
		res.ConfigDirEnv = strings.TrimSpace(env)
		res.ConfigDirEnvSet = true
	}

	// Упорядоченный список кандидатов-файлов: в каждом каталоге jsonc перед json.
	type candidate struct {
		path   string
		format FileFormat
	}
	var candidates []candidate
	seen := map[string]bool{}
	add := func(path string, format FileFormat) {
		if path == "" {
			return
		}
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
		key := strings.ToLower(filepath.Clean(path))
		if seen[key] {
			return
		}
		seen[key] = true
		candidates = append(candidates, candidate{path, format})
	}

	for _, dir := range configDirCandidates() {
		add(filepath.Join(dir, "opencode.jsonc"), FormatJSONC)
		add(filepath.Join(dir, "opencode.json"), FormatJSON)
	}
	for _, p := range extraPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		format := FormatJSON
		if strings.HasSuffix(strings.ToLower(p), ".jsonc") {
			format = FormatJSONC
		}
		add(p, format)
	}

	recommended := ""
	for _, c := range candidates {
		cf := inspectFile(c.path, c.format)
		res.Files = append(res.Files, cf)
		if cf.Exists && recommended == "" {
			recommended = cf.Path
		}
	}
	if recommended == "" {
		recommended = DefaultConfigPath()
	}
	res.RecommendedPath = recommended
	return res, nil
}

// inspectFile собирает информацию об одном файле конфигурации.
func inspectFile(path string, format FileFormat) ConfigFile {
	cf := ConfigFile{Path: path, Format: format}
	if st, err := os.Stat(path); err == nil && !st.IsDir() {
		cf.Exists = true
		cf.Size = st.Size()
		cf.ModTime = st.ModTime()
		cf.Writable = isWritable(path)
		if raw, err := os.ReadFile(path); err == nil {
			cf.Version = DetectVersion(raw)
		}
		cf.BackupCount = len(ListBackups(path))
	} else {
		// Для несуществующего файла проверяем права каталога.
		dir := filepath.Dir(path)
		if di, err := os.Stat(dir); err == nil && di.IsDir() {
			cf.Writable = isDirWritable(dir)
		} else {
			// Каталог ещё не создан — сможем создать при Apply.
			cf.Writable = true
		}
		cf.Version = 2
	}
	return cf
}

// stripBOM снимает UTF-8 BOM, который часто добавляют редакторы Windows.
func stripBOM(s string) string { return strings.TrimPrefix(s, "\uFEFF") }

// DetectVersion определяет версию схемы: V2 при наличии "providers" (множ.),
// V1 при "provider" (единств.); иначе V2 для новых/пустых конфигов.
func DetectVersion(raw []byte) int {
	raw = []byte(stripBOM(string(raw)))
	jsonish := jsonc.ToJSON(raw)
	if !gjson.ValidBytes(jsonish) {
		// Битый JSONC — не угадываем; патчер вернёт ошибку валидации.
		if gjson.GetBytes(raw, "providers").Exists() {
			return 2
		}
		if gjson.GetBytes(raw, "provider").Exists() {
			return 1
		}
		return 2
	}
	if gjson.GetBytes(jsonish, "providers").Exists() {
		return 2
	}
	if gjson.GetBytes(jsonish, "provider").Exists() {
		return 1
	}
	return 2
}

// isWritable проверяет, можно ли открыть файл на запись.
func isWritable(path string) bool {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

// isDirWritable проверяет возможность создания файла в каталоге.
func isDirWritable(dir string) bool {
	probe := filepath.Join(dir, ".ocpool-write-test")
	if err := os.WriteFile(probe, []byte("x"), 0o600); err != nil {
		return false
	}
	_ = os.Remove(probe)
	return true
}

// sortedBackupInfos сортирует бэкапы по времени (новые первые).
func sortedBackupInfos(infos []BackupInfo) {
	sort.Slice(infos, func(i, j int) bool { return infos[i].Time.After(infos[j].Time) })
}
