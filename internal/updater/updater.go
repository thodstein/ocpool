// Package updater реализует самообновление OCPool из GitHub Releases:
// проверку версии, скачивание ассета (публичный/приватный репозиторий через PAT),
// строгую проверку SHA256 по checksums.txt и безопасную замену .exe на Windows.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// DefaultRepo — репозиторий GitHub "owner/repo"; переопределяется через -ldflags.
var DefaultRepo = "thodstein/ocpool"

// Имена ассетов релиза.
const (
	AssetGUI     = "ocpool-windows-amd64.exe"
	AssetConsole = "ocpool-windows-amd64-console.exe"
	AssetSums    = "checksums.txt"
	CleanupFlag  = "--cleanup-old"
)

// Info — информация о доступном релизе.
type Info struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	UpdateAvailable bool   `json:"update_available"`
	ReleaseNotes    string `json:"release_notes"`
	PublishedAt     string `json:"published_at"`
	AssetName       string `json:"asset_name"`
}

// Hooks — колбэки приложения перед заменой бинарника.
type Hooks struct {
	// Prepare вызывается перед заменой: остановить sing-box (Job Object),
	// выполнить PRAGMA wal_checkpoint(TRUNCATE) и закрыть SQLite, остановить
	// HTTP-сервер и освободить Named Mutex. После успешного Prepare процесс
	// должен завершиться сразу после возврата из Apply.
	Prepare func() error
	// BeforeExit — необязательный вызов после успешного запуска новой версии.
	BeforeExit func()
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	Body        string    `json:"body"`
	PublishedAt time.Time `json:"published_at"`
	Prerelease  bool      `json:"prerelease"`
	Assets      []ghAsset `json:"assets"`
}

type ghAsset struct {
	ID                 int64  `json:"id"`
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// Service — сервис обновлений.
type Service struct {
	Repo    string
	Current string
	Token   func(ctx context.Context) string
	Hooks   Hooks
	Client  *http.Client
	APIBase string // для тестов; по умолчанию https://api.github.com
	ExePath string // для тестов; по умолчанию os.Executable()
	// Spawn — запуск новой версии (для тестов подменяется).
	Spawn func(exePath, flag string) error
}

// New создаёт сервис.
func New(currentVersion string) *Service {
	return &Service{
		Repo:    DefaultRepo,
		Current: currentVersion,
		Client:  &http.Client{Timeout: 0},
		APIBase: "https://api.github.com",
	}
}

func (s *Service) apiBase() string {
	if s.APIBase != "" {
		return strings.TrimRight(s.APIBase, "/")
	}
	return "https://api.github.com"
}

func (s *Service) token(ctx context.Context) string {
	if s.Token == nil {
		return ""
	}
	return s.Token(ctx)
}

func (s *Service) exePath() (string, error) {
	if s.ExePath != "" {
		return s.ExePath, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

func (s *Service) getRecentRelease(ctx context.Context) (*ghRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/latest", s.apiBase(), s.Repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "OCPool-Updater")
	if tok := s.token(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub API: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GitHub API вернул %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel ghRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

func (s *Service) findAsset(rel *ghRelease, name string) *ghAsset {
	for i := range rel.Assets {
		if rel.Assets[i].Name == name {
			return &rel.Assets[i]
		}
	}
	return nil
}

// Check проверяет наличие обновления.
func (s *Service) Check(ctx context.Context) (*Info, error) {
	rel, err := s.getRecentRelease(ctx)
	if err != nil {
		return nil, err
	}
	latest := strings.TrimSpace(rel.TagName)
	info := &Info{
		CurrentVersion:  s.Current,
		LatestVersion:   latest,
		UpdateAvailable: CompareVersions(latest, s.Current) > 0,
		ReleaseNotes:    rel.Body,
		PublishedAt:     rel.PublishedAt.Format(time.RFC3339),
	}
	assetName := AssetGUI
	if runtime.GOOS != "windows" {
		assetName = AssetGUI // релизы содержат windows-бинарники
	}
	if a := s.findAsset(rel, assetName); a != nil {
		info.AssetName = a.Name
	}
	return info, nil
}

// ParseSemver разбирает "v1.2.3" / "1.2.3" / "v1.2.3-lx.1" в major/minor/patch.
func ParseSemver(v string) (major, minor, patch int, ok bool) {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 2 {
		return 0, 0, 0, false
	}
	nums := make([]int, 3)
	for i := 0; i < len(parts) && i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil {
			return 0, 0, 0, false
		}
		nums[i] = n
	}
	return nums[0], nums[1], nums[2], true
}

// CompareVersions возвращает 1, если a > b; -1 если a < b; 0 если равны.
// Dev-версии ("v1.0.0-dev") считаются меньше любого релиза той же базы.
func CompareVersions(a, b string) int {
	amaj, amin, apat, aok := ParseSemver(a)
	bmaj, bmin, bpat, bok := ParseSemver(b)
	if !aok && !bok {
		return strings.Compare(a, b)
	}
	if !aok {
		return -1
	}
	if !bok {
		return 1
	}
	if amaj != bmaj {
		return cmpInt(amaj, bmaj)
	}
	if amin != bmin {
		return cmpInt(amin, bmin)
	}
	if apat != bpat {
		return cmpInt(apat, bpat)
	}
	// Одинаковая база: релиз > prerelease/dev.
	aPre := strings.Contains(a, "-")
	bPre := strings.Contains(b, "-")
	if aPre != bPre {
		if aPre {
			return -1
		}
		return 1
	}
	return 0
}

func cmpInt(a, b int) int {
	if a > b {
		return 1
	}
	if a < b {
		return -1
	}
	return 0
}

// progressFunc — колбэк прогресса (стадия, процент, сообщение).
type progressFunc func(stage string, percent int, message string)

// Apply выполняет полный цикл обновления: проверка → скачивание → SHA256 →
// Prepare → подмена exe → запуск новой версии с --cleanup-old.
func (s *Service) Apply(ctx context.Context, progress func(stage string, percent int, message string)) error {
	if progress == nil {
		progress = func(string, int, string) {}
	}
	info, err := s.Check(ctx)
	if err != nil {
		return err
	}
	if !info.UpdateAvailable {
		return errors.New("установлена последняя версия")
	}
	rel, err := s.getRecentRelease(ctx)
	if err != nil {
		return err
	}
	assetName := AssetGUI
	if runtime.GOOS != "windows" {
		// На не-Windows для тестов/разработки допускаем обновление того же файла.
		assetName = AssetGUI
	}
	asset := s.findAsset(rel, assetName)
	if asset == nil {
		return fmt.Errorf("в релизе %s нет ассета %s", rel.TagName, assetName)
	}
	sumsAsset := s.findAsset(rel, AssetSums)
	if sumsAsset == nil {
		return fmt.Errorf("в релизе %s нет %s — проверка SHA256 невозможна", rel.TagName, AssetSums)
	}

	exePath, err := s.exePath()
	if err != nil {
		return err
	}
	newPath := exePath + ".new"

	// 1. Скачивание нового бинарника с прогрессом.
	progress("download", 1, "Скачивание "+asset.Name+"…")
	if err := s.downloadAsset(ctx, asset, newPath, func(pct int) {
		progress("download", 1+pct*79/100, fmt.Sprintf("Скачано %d%%", pct))
	}); err != nil {
		return fmt.Errorf("скачивание: %w", err)
	}
	defer func() {
		// Убираем временный файл, если он не был перемещён.
		if _, err := os.Stat(newPath); err == nil {
			_ = os.Remove(newPath)
		}
	}()

	// 2. Скачивание checksums.txt и строгая проверка SHA256.
	progress("verify", 82, "Проверка SHA256…")
	sumsData, err := s.downloadAssetBytes(ctx, sumsAsset, 1<<20)
	if err != nil {
		return fmt.Errorf("скачивание checksums.txt: %w", err)
	}
	expected := parseChecksums(sumsData, asset.Name)
	if expected == "" {
		return fmt.Errorf("в checksums.txt нет записи для %s", asset.Name)
	}
	actual, err := fileSHA256(newPath)
	if err != nil {
		return err
	}
	if !strings.EqualFold(actual, expected) {
		_ = os.Remove(newPath)
		return fmt.Errorf("SHA256 не совпадает: ожидалось %s, получено %s — обновление отменено", expected, actual)
	}
	progress("verify", 88, "SHA256 подтверждён")

	// 3. Подготовка приложения к замене.
	progress("prepare", 90, "Остановка сервисов и checkpoint БД…")
	if s.Hooks.Prepare != nil {
		if err := s.Hooks.Prepare(); err != nil {
			return fmt.Errorf("подготовка к замене: %w", err)
		}
	}

	// 4. Подмена бинарника.
	progress("replace", 94, "Замена исполняемого файла…")
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	// На Windows переименование запущенного exe разрешено.
	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("переименование текущего exe: %w", err)
	}
	if err := moveFile(newPath, exePath); err != nil {
		// Откат: возвращаем старый файл на место.
		_ = os.Rename(oldPath, exePath)
		return fmt.Errorf("установка нового exe: %w", err)
	}

	// 5. Запуск новой версии с --cleanup-old.
	progress("restart", 98, "Запуск новой версии…")
	spawn := s.Spawn
	if spawn == nil {
		spawn = spawnNew
	}
	if err := spawn(exePath, CleanupFlag); err != nil {
		return fmt.Errorf("запуск новой версии: %w", err)
	}
	progress("done", 100, "Обновление установлено")
	if s.Hooks.BeforeExit != nil {
		s.Hooks.BeforeExit()
	}
	return nil
}

// downloadAsset скачивает ассет релиза через GitHub API (работает и для private).
func (s *Service) downloadAsset(ctx context.Context, asset *ghAsset, dst string, onPercent func(int)) error {
	url := fmt.Sprintf("%s/repos/%s/releases/assets/%d", s.apiBase(), s.Repo, asset.ID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "OCPool-Updater")
	if tok := s.token(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("ассет %s: HTTP %d: %s", asset.Name, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	defer f.Close()

	total := resp.ContentLength
	if total <= 0 {
		total = asset.Size
	}
	var written int64
	buf := make([]byte, 64*1024)
	lastPct := -1
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			written += int64(n)
			if total > 0 {
				pct := int(written * 100 / total)
				if pct != lastPct {
					lastPct = pct
					onPercent(pct)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return f.Sync()
}

// downloadAssetBytes скачивает небольшой ассет (checksums.txt) в память.
func (s *Service) downloadAssetBytes(ctx context.Context, asset *ghAsset, limit int64) ([]byte, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/assets/%d", s.apiBase(), s.Repo, asset.ID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "OCPool-Updater")
	if tok := s.token(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// parseChecksums ищет строку "<sha256>  <filename>" для filename.
func parseChecksums(data []byte, filename string) string {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			name := strings.TrimPrefix(fields[len(fields)-1], "*")
			if name == filename || filepath.Base(name) == filename {
				return strings.ToLower(fields[0])
			}
		}
	}
	return ""
}

func fileSHA256(path string) (string, error) {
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

// moveFile переносит файл (с заменой) в пределах диска.
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Возможен отказ rename (антивирус/блокировка) — копируем.
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}

// spawnNew запускает новый бинарник в отдельном процессе.
func spawnNew(exePath, flag string) error {
	cmd := exec.Command(exePath, flag)
	cmd.Dir = filepath.Dir(exePath)
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.Stdin = nil
	configureDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	return nil
}

// CleanupOld удаляет ocpool.exe.old (вызывается новой версией с --cleanup-old).
func CleanupOld() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	old := exe + ".old"
	for i := 0; i < 10; i++ {
		if err := os.Remove(old); err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}
