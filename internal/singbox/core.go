package singbox

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const userAgent = "ocpool-singbox-manager"

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)

func stripANSI(s string) string { return ansiEscape.ReplaceAllString(s, "") }

func coreVersion(flavor string) string {
	if flavor == FlavorLX {
		return LXVersion
	}
	return OfficialVersion
}

func coreRepo(flavor string) string {
	if flavor == FlavorLX {
		return "Leadaxe/sing-box-lx"
	}
	return "SagerNet/sing-box"
}

// coreAssetName возвращает имя релизного архива для текущей ОС/архитектуры.
// Для windows/amd64 это ровно имена из ТЗ.
func coreAssetName(flavor, version string) string {
	arch := runtime.GOARCH
	switch arch {
	case "amd64":
		arch = "amd64"
	case "arm64":
		arch = "arm64"
	case "386":
		arch = "386"
	}
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("sing-box-%s-windows-%s.zip", version, arch)
	}
	return fmt.Sprintf("sing-box-%s-linux-%s.tar.gz", version, arch)
}

func releaseDownloadBase(flavor, version string) string {
	return fmt.Sprintf("https://github.com/%s/releases/download/v%s", coreRepo(flavor), version)
}

// ---------------------------------------------------------------------------
// GitHub release metadata
// ---------------------------------------------------------------------------

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Assets  []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
}

func (m *Manager) httpClient() *http.Client {
	if m.cfg.HTTPClient != nil {
		return m.cfg.HTTPClient
	}
	return http.DefaultClient
}

func (m *Manager) fetchRelease(ctx context.Context, repo, tag string) (*ghRelease, error) {
	u := fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", repo, tag)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("запрос GitHub release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GitHub API ответил %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("разбор GitHub release: %w", err)
	}
	return &rel, nil
}

func (m *Manager) downloadSmall(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: статус %d", u, resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

// ---------------------------------------------------------------------------
// EnsureCore
// ---------------------------------------------------------------------------

// EnsureCore проверяет бинарник нужной версии; при отсутствии скачивает релиз,
// проверяет SHA256 (checksums-файл или GitHub asset digest), безопасно
// распаковывает sing-box(.exe) в BinDir под каноническим именем.
func (m *Manager) EnsureCore(ctx context.Context, progress func(stage string, pct int)) (string, error) {
	if progress == nil {
		progress = func(string, int) {}
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("singbox: EnsureCore отменён: %w", err)
	}

	flavor := m.currentFlavor()
	version := coreVersion(flavor)
	target := m.managedBinaryPath(flavor)

	// Ручной путь имеет наивысший приоритет и не скачивается.
	m.mu.Lock()
	override := m.binaryOverride
	m.mu.Unlock()
	if override != "" {
		if _, err := os.Stat(override); err != nil {
			return "", fmt.Errorf("singbox: заданный BinaryPath недоступен %q: %w", override, err)
		}
		v, verr := m.runVersion(ctx, override)
		m.markInstalled(override, v, flavor)
		if verr != nil {
			return override, fmt.Errorf("singbox: ручной бинарник %q не отвечает на `version`: %w", override, verr)
		}
		return override, nil
	}

	// Уже установлен и версия совпадает — повторно не скачиваем.
	if _, err := os.Stat(target); err == nil {
		if v, verr := m.runVersion(ctx, target); verr == nil && versionMatches(v, version) {
			m.markInstalled(target, v, flavor)
			progress("ready", 100)
			return target, nil
		}
	}

	if err := m.ensureDirs(); err != nil {
		return "", err
	}

	assetName := coreAssetName(flavor, version)
	tag := "v" + version

	progress("metadata", -1)
	rel, fetchErr := m.fetchRelease(ctx, coreRepo(flavor), tag)
	if fetchErr != nil {
		// Оффлайн или рейт-лимит GitHub API: продолжаем по прямым URL;
		// checksums попробуем скачать по стандартным именам, а digest будет
		// недоступен — тогда верификация честно завершится ошибкой.
		rel = nil
	}

	downloadURL := ""
	assetDigest := ""
	if rel != nil {
		for i := range rel.Assets {
			a := &rel.Assets[i]
			if a.Name == assetName {
				downloadURL = a.BrowserDownloadURL
				assetDigest = a.Digest
				break
			}
		}
	}
	if downloadURL == "" {
		downloadURL = releaseDownloadBase(flavor, version) + "/" + assetName
	}

	progress("checksum", -1)
	expectedHash, err := m.resolveExpectedHash(ctx, rel, flavor, version, assetName, assetDigest)
	if err != nil {
		return "", err
	}

	progress("download", 0)
	archivePath, err := m.downloadToBin(ctx, downloadURL, progress)
	if err != nil {
		return "", err
	}
	defer os.Remove(archivePath)

	progress("verify", -1)
	actualHash, err := sha256File(archivePath)
	if err != nil {
		return "", fmt.Errorf("singbox: хеширование архива: %w", err)
	}
	if !strings.EqualFold(actualHash, expectedHash) {
		return "", fmt.Errorf("singbox: SHA256 архива %s не совпадает: получен %s, ожидался %s",
			assetName, actualHash, strings.ToLower(expectedHash))
	}

	progress("extract", -1)
	if err := extractCoreArchive(archivePath, assetName, m.binDir(), target); err != nil {
		return "", err
	}

	v, verr := m.runVersion(ctx, target)
	if verr != nil {
		return target, fmt.Errorf("singbox: ядро распаковано в %s, но `version` не работает: %w", target, verr)
	}
	if !versionMatches(v, version) {
		return target, fmt.Errorf("singbox: версия распакованного ядра %q не соответствует пиннингу %q", v, version)
	}

	m.markInstalled(target, v, flavor)
	progress("done", 100)
	m.publish(map[string]any{
		"event":   "core_ready",
		"flavor":  flavor,
		"version": v,
		"path":    target,
	})
	return target, nil
}

func versionMatches(reported, pinned string) bool {
	reported = strings.TrimSpace(strings.TrimPrefix(reported, "v"))
	pinned = strings.TrimSpace(strings.TrimPrefix(pinned, "v"))
	if reported == "" {
		return false
	}
	return reported == pinned || strings.Contains(reported, pinned)
}

func (m *Manager) markInstalled(path, version, flavor string) {
	m.mu.Lock()
	m.status.Installed = true
	m.status.Version = version
	m.status.BinaryPath = path
	m.status.Flavor = flavor
	m.mu.Unlock()
	m.emit()
}

// ---------------------------------------------------------------------------
// Проверка контрольной суммы
// ---------------------------------------------------------------------------

func checksumCandidateNames(version string) []string {
	return []string{
		fmt.Sprintf("sing-box-%s-checksums.txt", version),
		"SHA256SUMS",
		"checksums.txt",
		"sha256sum.txt",
		fmt.Sprintf("sing-box-%s-checksums.txt", strings.TrimPrefix(version, "v")),
	}
}

func findChecksumAsset(rel *ghRelease, version string) *ghAsset {
	byName := make(map[string]*ghAsset, len(rel.Assets))
	for i := range rel.Assets {
		a := &rel.Assets[i]
		byName[strings.ToLower(a.Name)] = a
	}
	for _, name := range checksumCandidateNames(version) {
		if a, ok := byName[strings.ToLower(name)]; ok {
			return a
		}
	}
	for i := range rel.Assets {
		n := strings.ToLower(rel.Assets[i].Name)
		if strings.Contains(n, "checksum") || n == "sha256sums" ||
			strings.Contains(n, "sha256sum") || strings.HasSuffix(n, ".sha256") {
			return &rel.Assets[i]
		}
	}
	return nil
}

// resolveExpectedHash добывает эталонный SHA256: checksums-файл релиза,
// прямые candidate-URL (если API недоступен) или GitHub asset digest.
// Если ни один источник не даёт хеш — возвращает ошибку (без подмены).
func (m *Manager) resolveExpectedHash(ctx context.Context, rel *ghRelease, flavor, version, assetName, assetDigest string) (string, error) {
	if rel != nil {
		if asset := findChecksumAsset(rel, version); asset != nil {
			if data, err := m.downloadSmall(ctx, asset.BrowserDownloadURL); err == nil {
				if h := parseChecksumForAsset(data, assetName); h != "" {
					return h, nil
				}
			}
		}
	} else {
		for _, name := range checksumCandidateNames(version) {
			u := releaseDownloadBase(flavor, version) + "/" + name
			if data, err := m.downloadSmall(ctx, u); err == nil {
				if h := parseChecksumForAsset(data, assetName); h != "" {
					return h, nil
				}
			}
		}
	}

	if h := normalizeHash(assetDigest); h != "" {
		return h, nil
	}

	return "", fmt.Errorf(
		"singbox: невозможно проверить SHA256 для %s: в релизе нет checksums-файла и отсутствует GitHub asset digest; установка отклонена",
		assetName)
}

var (
	opensslChecksumRe = regexp.MustCompile(`(?i)SHA256\s*\(([^)]+)\)\s*=\s*([0-9a-f]{64})`)
	hexHashRe         = regexp.MustCompile(`(?i)\b([0-9a-f]{64})\b`)
)

func normalizeHash(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "sha256:")
	s = strings.TrimSpace(s)
	if len(s) == 64 && hexHashRe.MatchString(s) {
		return strings.ToLower(s)
	}
	return ""
}

// parseChecksumForAsset ищет в тексте checksums строку, относящуюся к assetName,
// и возвращает hex-хеш. Поддерживает формат sha256sum ("<hash>  <file>") и
// OpenSSL ("SHA256 (file) = hash").
func parseChecksumForAsset(data []byte, assetName string) string {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if mm := opensslChecksumRe.FindStringSubmatch(line); len(mm) == 3 {
			if filepath.Base(mm[1]) == assetName {
				return strings.ToLower(mm[2])
			}
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := normalizeHash(fields[0])
		if hash == "" {
			if h := hexHashRe.FindString(fields[0]); h != "" {
				hash = strings.ToLower(h)
			}
		}
		nameField := strings.TrimPrefix(fields[len(fields)-1], "*")
		if hash != "" && (filepath.Base(nameField) == assetName ||
			nameField == assetName || strings.HasSuffix(nameField, "/"+assetName)) {
			return hash
		}
		// Запасной вариант: строка содержит имя ассета и хеш где-то в начале.
		if hash != "" && strings.Contains(line, assetName) {
			return hash
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Скачивание
// ---------------------------------------------------------------------------

type countingReader struct {
	r        io.Reader
	read     int64
	total    int64
	lastPct  int
	progress func(stage string, pct int)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.read += int64(n)
		if c.total > 0 {
			pct := int(c.read * 100 / c.total)
			if pct > 100 {
				pct = 100
			}
			if pct != c.lastPct {
				c.lastPct = pct
				c.progress("download", pct)
			}
		}
	}
	return n, err
}

func (m *Manager) downloadToBin(ctx context.Context, u string, progress func(string, int)) (string, error) {
	if err := os.MkdirAll(m.binDir(), 0o700); err != nil {
		return "", fmt.Errorf("singbox: создать BinDir: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("singbox: скачивание %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("singbox: скачивание %s: статус %d: %s", u, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	total := resp.ContentLength
	if total <= 0 {
		progress("download", -1)
	} else {
		progress("download", 0)
	}

	f, err := os.CreateTemp(m.binDir(), "core-download-*.part")
	if err != nil {
		return "", fmt.Errorf("singbox: создать временный файл в BinDir: %w", err)
	}
	tmpName := f.Name()
	committed := false
	defer func() {
		if !committed {
			_ = f.Close()
			_ = os.Remove(tmpName)
		}
	}()

	cr := &countingReader{r: resp.Body, total: total, progress: progress}
	if _, err := io.Copy(f, cr); err != nil {
		return "", fmt.Errorf("singbox: запись архива: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("singbox: закрытие архива: %w", err)
	}
	committed = true
	progress("download", 100)
	return tmpName, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ---------------------------------------------------------------------------
// Распаковка (zip + tar.gz) с защитой от zip-slip
// ---------------------------------------------------------------------------

func extractCoreArchive(archivePath, assetName, binDir, targetPath string) error {
	if err := ensureWithinDir(binDir, targetPath); err != nil {
		return err
	}
	lower := strings.ToLower(assetName)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return extractCoreZip(archivePath, targetPath)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return extractCoreTarGz(archivePath, targetPath)
	default:
		return fmt.Errorf("singbox: неподдерживаемый формат архива %q", assetName)
	}
}

// isCoreBinaryEntry сопоставляет имя файла в архиве с целевым бинарником.
func isCoreBinaryEntry(name string) bool {
	base := filepath.Base(filepath.FromSlash(name))
	return strings.EqualFold(base, "sing-box.exe") || base == "sing-box"
}

// safeArchiveEntry отклоняет абсолютные пути и элементы ".." (zip-slip).
func safeArchiveEntry(name string) bool {
	unix := strings.ReplaceAll(name, "\\", "/")
	if filepath.IsAbs(name) || strings.HasPrefix(unix, "/") {
		return false
	}
	for _, part := range strings.Split(unix, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func ensureWithinDir(dir, target string) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absDir, absTarget)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("singbox: путь %q выходит за пределы BinDir %q", target, dir)
	}
	return nil
}

func extractCoreZip(archivePath, targetPath string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("singbox: открыть zip: %w", err)
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !isCoreBinaryEntry(f.Name) {
			continue
		}
		if !safeArchiveEntry(f.Name) {
			return fmt.Errorf("singbox: небезопасный путь в архиве: %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("singbox: открыть %q в zip: %w", f.Name, err)
		}
		err = writeBinaryToTarget(rc, targetPath)
		_ = rc.Close()
		if err != nil {
			return err
		}
		return nil
	}
	return errors.New("singbox: в zip-архиве не найден sing-box(.exe)")
}

func extractCoreTarGz(archivePath, targetPath string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("singbox: открыть tar.gz: %w", err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("singbox: открыть gzip: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("singbox: чтение tar: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || !isCoreBinaryEntry(hdr.Name) {
			continue
		}
		if !safeArchiveEntry(hdr.Name) {
			return fmt.Errorf("singbox: небезопасный путь в архиве: %q", hdr.Name)
		}
		if err := writeBinaryToTarget(tr, targetPath); err != nil {
			return err
		}
		return nil
	}
	return errors.New("singbox: в tar.gz-архиве не найден sing-box")
}

func writeBinaryToTarget(r io.Reader, targetPath string) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("singbox: создать каталог для бинарника: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "core-bin-*.tmp")
	if err != nil {
		return fmt.Errorf("singbox: создать временный бинарник: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := io.Copy(tmp, r); err != nil {
		return fmt.Errorf("singbox: распаковка бинарника: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil && runtime.GOOS != "windows" {
		return fmt.Errorf("singbox: chmod бинарника: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return fmt.Errorf("singbox: установить %s (возможно, процесс ещё запущен — остановите его): %w", targetPath, err)
	}
	committed = true
	return nil
}

// ---------------------------------------------------------------------------
// Установленная версия и проверка конфига
// ---------------------------------------------------------------------------

var versionLineRe = regexp.MustCompile(`(?i)sing-box\s+version\s+([A-Za-z0-9][A-Za-z0-9._+\-]*)`)

// parseVersionOutput извлекает версию из вывода `sing-box version`.
func parseVersionOutput(out string) string {
	if m := versionLineRe.FindStringSubmatch(out); len(m) == 2 {
		return strings.TrimPrefix(m[1], "v")
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		for i, tok := range fields {
			if strings.EqualFold(tok, "version") && i+1 < len(fields) {
				return strings.TrimPrefix(fields[i+1], "v")
			}
		}
	}
	return ""
}

// InstalledVersion запускает <binary> version и парсит версию.
// Если бинарник не установлен, возвращает ("", nil).
func (m *Manager) InstalledVersion(ctx context.Context) (string, error) {
	bin := m.resolveBinary()
	if _, err := os.Stat(bin); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("singbox: проверка бинарника: %w", err)
	}
	return m.runVersion(ctx, bin)
}

func (m *Manager) runVersion(ctx context.Context, bin string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cmd := m.execContext(ctx, bin, "version")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("singbox: %s version: %w (вывод: %s)",
			bin, err, truncateString(stripANSI(out.String()), 500))
	}
	v := parseVersionOutput(out.String())
	if v == "" {
		return "", fmt.Errorf("singbox: не удалось распарсить версию из вывода: %q",
			truncateString(stripANSI(out.String()), 200))
	}
	return v, nil
}

// CheckConfig выполняет `<binary> check -c <path>` и возвращает ошибку с выводом
// при невалидном конфиге.
func (m *Manager) CheckConfig(ctx context.Context, configPath string) error {
	bin := m.resolveBinary()
	if strings.TrimSpace(configPath) == "" {
		configPath = m.configFilePath()
	}
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf("singbox: бинарник не найден (%s): вызовите EnsureCore или задайте BinaryPath: %w", bin, err)
	}
	if _, err := os.Stat(configPath); err != nil {
		return fmt.Errorf("singbox: конфиг не найден (%s): %w", configPath, err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	cmd := m.execContext(ctx, bin, "check", "-c", configPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("singbox: проверка конфига %q не пройдена: %w\n%s",
			configPath, err, truncateString(stripANSI(out.String()), 4000))
	}
	return nil
}
