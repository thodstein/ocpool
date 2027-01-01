package opencode

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
	"github.com/tidwall/sjson"
)

// PatchOptions — параметры неразрушающего патча провайдера.
type PatchOptions struct {
	BaseURL    string
	APIKey     string
	Canonical  string
	Models     []ModelInfo
	SyncModels bool
	ProviderID string
}

// PatchResult — результат preview/apply/remove.
type PatchResult struct {
	Path       string     `json:"path"`
	Format     FileFormat `json:"format"`
	Version    int        `json:"version"`
	Original   string     `json:"original,omitempty"`
	Patched    string     `json:"patched,omitempty"`
	Diff       string     `json:"diff,omitempty"`
	BackupPath string     `json:"backup_path,omitempty"`
	Changed    bool       `json:"changed"`
}

func (o *PatchOptions) providerID() string {
	if strings.TrimSpace(o.ProviderID) != "" {
		return strings.TrimSpace(o.ProviderID)
	}
	return ProviderID
}

func (o *PatchOptions) canonical() string {
	if strings.TrimSpace(o.Canonical) != "" {
		return strings.TrimSpace(o.Canonical)
	}
	return "opencode-go"
}

// readRaw читает файл либо возвращает пустой JSON-объект для нового файла.
// UTF-8 BOM снимается, чтобы sjson/jsonc корректно разбирали документ.
func readRaw(path string) (string, FileFormat, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "{}", FormatJSONC, nil
		}
		return "", "", err
	}
	format := FormatJSON
	if strings.HasSuffix(strings.ToLower(path), ".jsonc") {
		format = FormatJSONC
	}
	return stripBOM(string(raw)), format, nil
}

// jsonEqual сравнивает два JSON-значения семантически (без учёта пробелов/порядка ключей).
func jsonEqual(a, b json.RawMessage) bool {
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		return false
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

// verifyNonDestructive — «железный» guard неразрушающего патчинга: сверяет
// original и patched и гарантирует, что изменилась ТОЛЬКО ветка нашего
// провайдера, а все остальные секции (включая встроенные opencode/opencode-go)
// остались семантически идентичными. При любом расхождении патч отменяется.
func verifyNonDestructive(original, patched string, version int, providerID string) error {
	origClean := jsonc.ToJSON([]byte(stripBOM(original)))
	patchedClean := jsonc.ToJSON([]byte(stripBOM(patched)))
	if !gjson.ValidBytes(origClean) {
		return errors.New("исходный конфиг не является валидным JSON/JSONC — патч отменён")
	}
	if !gjson.ValidBytes(patchedClean) {
		return errors.New("после патча конфиг невалиден — патч отменён")
	}
	var om, pm map[string]json.RawMessage
	if err := json.Unmarshal(origClean, &om); err != nil {
		return fmt.Errorf("разбор исходного конфига: %w", err)
	}
	if err := json.Unmarshal(patchedClean, &pm); err != nil {
		return fmt.Errorf("разбор пропатченного конфига: %w", err)
	}
	container := "providers"
	if version == 1 {
		container = "provider"
	}
	for k, ov := range om {
		pv, ok := pm[k]
		if !ok {
			return fmt.Errorf("патч удалил секцию %q — отменено", k)
		}
		if k != container {
			if !jsonEqual(ov, pv) {
				return fmt.Errorf("патч изменил секцию %q — отменено", k)
			}
			continue
		}
		// Контейнер провайдеров: все соседние провайдеры должны остаться нетронутыми.
		var oc, pc map[string]json.RawMessage
		if json.Unmarshal(ov, &oc) == nil && json.Unmarshal(pv, &pc) == nil {
			for pk, pov := range oc {
				if pk == providerID {
					continue
				}
				ppv, ok := pc[pk]
				if !ok || !jsonEqual(pov, ppv) {
					return fmt.Errorf("патч затронул провайдера %q — отменено", pk)
				}
			}
		} else if !jsonEqual(ov, pv) {
			return fmt.Errorf("патч изменил секцию %q — отменено", k)
		}
	}
	return nil
}

// validateJSONC убеждается, что после патча JSONC остаётся валидным (комментарии
// вырезаются через jsonc.ToJSON перед проверкой).
func validateJSONC(patched string) error {
	clean := jsonc.ToJSON([]byte(patched))
	if !gjson.ValidBytes(clean) {
		return errors.New("после патча конфиг перестал быть валидным JSON/JSONC")
	}
	return nil
}

// fixDuplicateCommas убирает двойные запятые вне строк и комментариев.
// Это нужно, когда sjson вставляет новый ключ в объект, последний элемент
// которого уже имеет висячую запятую (trailing comma, допустимую в JSONC):
// sjson добавляет ещё одну запятую и получается ", ," — невалидный JSONC.
// Одиночные висячие запятые и все комментарии сохраняются как есть.
func fixDuplicateCommas(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSig := byte(0) // последний значимый символ вне строк/комментариев
	inString := false
	inLineComment := false
	inBlockComment := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inLineComment {
			b.WriteByte(c)
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			b.WriteByte(c)
			if c == '*' && i+1 < len(s) && s[i+1] == '/' {
				b.WriteByte('/')
				i++
				inBlockComment = false
			}
			continue
		}
		if inString {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(s) {
				b.WriteByte(s[i+1])
				i++
				continue
			}
			if c == '"' {
				inString = false
				lastSig = '"'
			}
			continue
		}
		switch c {
		case '"':
			inString = true
			b.WriteByte(c)
		case '/':
			if i+1 < len(s) && s[i+1] == '/' {
				inLineComment = true
				b.WriteByte(c)
			} else if i+1 < len(s) && s[i+1] == '*' {
				inBlockComment = true
				b.WriteByte(c)
			} else {
				b.WriteByte(c)
				lastSig = c
			}
		case ',':
			if lastSig == ',' {
				continue // дублирующаяся запятая — drop
			}
			b.WriteByte(c)
			lastSig = ','
		case ' ', '\t', '\r', '\n':
			b.WriteByte(c)
		default:
			b.WriteByte(c)
			lastSig = c
		}
	}
	return b.String()
}

// sjsonSet — sjson.Set с последующей нормализацией двойных запятых (JSONC trailing commas).
func sjsonSet(doc, path string, val any) (string, error) {
	out, err := sjson.Set(doc, path, val)
	if err != nil {
		return doc, err
	}
	return fixDuplicateCommas(out), nil
}

// buildPatched строит новое содержимое конфига в памяти.
func buildPatched(original string, version int, opts PatchOptions) (string, error) {
	id := opts.providerID()
	out := original
	var err error

	if version == 1 {
		base := "provider." + id
		if out, err = sjsonSet(out, base+".npm", "@ai-sdk/openai-compatible"); err != nil {
			return "", err
		}
		if out, err = sjsonSet(out, base+".name", "OCPool Free Pool"); err != nil {
			return "", err
		}
		if out, err = sjsonSet(out, base+".options.baseURL", opts.BaseURL); err != nil {
			return "", err
		}
		if out, err = sjsonSet(out, base+".options.apiKey", opts.APIKey); err != nil {
			return "", err
		}
		if opts.SyncModels && len(opts.Models) > 0 {
			models := map[string]any{}
			for _, m := range opts.Models {
				name := m.Name
				if name == "" {
					name = m.ID
				}
				// tool_call: true — OpenCode отдаёт локальные инструменты только
				// моделям с этой возможностью (иначе агенту доступен лишь google:search).
				models[m.ID] = map[string]any{"name": name, "tool_call": true}
			}
			if out, err = sjsonSet(out, base+".models", models); err != nil {
				return "", err
			}
		}
		return out, nil
	}

	// V2: providers.<id>.canonical + settings.{baseURL,apiKey}.
	base := "providers." + id
	if out, err = sjsonSet(out, base+".canonical", opts.canonical()); err != nil {
		return "", err
	}
	if out, err = sjsonSet(out, base+".settings.baseURL", opts.BaseURL); err != nil {
		return "", err
	}
	if out, err = sjsonSet(out, base+".settings.apiKey", opts.APIKey); err != nil {
		return "", err
	}
	// Модели V2 не перезаписываем без явной синхронизации (правило каталога).
	if opts.SyncModels && len(opts.Models) > 0 {
		models := map[string]any{}
		for _, m := range opts.Models {
			name := m.Name
			if name == "" {
				name = m.ID
			}
			// tool_call: true — локальные инструменты OpenCode (read/edit/shell/...).
			models[m.ID] = map[string]any{"name": name, "tool_call": true}
		}
		if out, err = sjsonSet(out, base+".models", models); err != nil {
			return "", err
		}
	}
	return out, nil
}

// PreviewPatch строит патч без записи на диск и возвращает diff.
func PreviewPatch(path string, opts PatchOptions) (*PatchResult, error) {
	original, format, err := readRaw(path)
	if err != nil {
		return nil, err
	}
	version := DetectVersion([]byte(original))
	patched, err := buildPatched(original, version, opts)
	if err != nil {
		return nil, fmt.Errorf("построение патча: %w", err)
	}
	if err := validateJSONC(patched); err != nil {
		return nil, err
	}
	if err := verifyNonDestructive(original, patched, version, opts.providerID()); err != nil {
		return nil, err
	}
	return &PatchResult{
		Path:     path,
		Format:   format,
		Version:  version,
		Original: original,
		Patched:  patched,
		Diff:     UnifiedDiff(original, patched, path),
		Changed:  original != patched,
	}, nil
}

// ApplyPatch создаёт бэкап и атомарно применяет патч.
func ApplyPatch(path string, opts PatchOptions) (*PatchResult, error) {
	preview, err := PreviewPatch(path, opts)
	if err != nil {
		return nil, err
	}
	backup, err := CreateBackup(path)
	if err != nil {
		return nil, fmt.Errorf("создание бэкапа: %w", err)
	}
	if err := atomicWrite(path, []byte(preview.Patched), 0o600); err != nil {
		return nil, fmt.Errorf("запись конфига: %w", err)
	}
	preview.BackupPath = backup
	return preview, nil
}

// RemoveProvider удаляет только ветку кастомного провайдера.
func RemoveProvider(path, providerID string) (*PatchResult, error) {
	if strings.TrimSpace(providerID) == "" {
		providerID = ProviderID
	}
	original, format, err := readRaw(path)
	if err != nil {
		return nil, err
	}
	version := DetectVersion([]byte(original))

	// Удаляем и V1, и V2 ветки на всякий случай (в файле может быть одна из них).
	patched := original
	for _, p := range []string{"providers." + providerID, "provider." + providerID} {
		if gjson.GetBytes(jsonc.ToJSON([]byte(patched)), p).Exists() {
			patched, err = sjson.Delete(patched, p)
			if err != nil {
				return nil, fmt.Errorf("удаление %s: %w", p, err)
			}
			patched = fixDuplicateCommas(patched)
		}
	}
	if err := validateJSONC(patched); err != nil {
		return nil, err
	}
	if err := verifyNonDestructive(original, patched, version, providerID); err != nil {
		return nil, err
	}
	backup, err := CreateBackup(path)
	if err != nil {
		return nil, err
	}
	if err := atomicWrite(path, []byte(patched), 0o600); err != nil {
		return nil, err
	}
	return &PatchResult{
		Path: path, Format: format, Version: version,
		Original: original, Patched: patched,
		Diff:       UnifiedDiff(original, patched, path),
		BackupPath: backup, Changed: original != patched,
	}, nil
}

// ReadConfigModels читает список моделей провайдера из конфига (V1/V2).
func ReadConfigModels(path, providerID string) ([]string, error) {
	if providerID == "" {
		providerID = ProviderID
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	clean := jsonc.ToJSON(raw)
	version := DetectVersion(raw)
	var modelsPath string
	if version == 1 {
		modelsPath = "provider." + providerID + ".models"
	} else {
		modelsPath = "providers." + providerID + ".models"
	}
	res := gjson.GetBytes(clean, modelsPath)
	if !res.Exists() {
		return nil, nil
	}
	var ids []string
	if res.IsObject() {
		res.ForEach(func(key, _ gjson.Result) bool {
			ids = append(ids, key.String())
			return true
		})
	} else if res.IsArray() {
		res.ForEach(func(_, v gjson.Result) bool {
			if id := v.Get("id"); id.Exists() {
				ids = append(ids, id.String())
			} else {
				ids = append(ids, v.String())
			}
			return true
		})
	}
	return ids, nil
}
