package opencode

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	backupSuffix  = ".ocpool.bak."
	maxBackups    = 5
	backupTimeFmt = "20060102-150405"
)

// backupPathFor строит имя бэкапа с меткой времени.
func backupPathFor(path string, at time.Time) string {
	return path + backupSuffix + at.Format(backupTimeFmt)
}

// CreateBackup копирует файл в бэкап с меткой времени и ротирует старые
// (хранится не более maxBackups последних).
func CreateBackup(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil // нечего бэкапить (новый файл)
		}
		return "", err
	}
	backupPath := backupPathFor(path, time.Now())
	// Защита от коллизии в одну секунду.
	if _, err := os.Stat(backupPath); err == nil {
		backupPath = fmt.Sprintf("%s-%d", backupPath, time.Now().UnixNano()%1000)
	}
	if err := atomicWrite(backupPath, raw, 0o600); err != nil {
		return "", err
	}
	if err := rotateBackups(path); err != nil {
		return backupPath, err
	}
	return backupPath, nil
}

// rotateBackups оставляет maxBackups самых свежих бэкапов.
func rotateBackups(path string) error {
	backups := ListBackups(path)
	if len(backups) <= maxBackups {
		return nil
	}
	// ListBackups возвращает новые первыми; удаляем хвост.
	for _, b := range backups[maxBackups:] {
		_ = os.Remove(b.Path)
	}
	return nil
}

// ListBackups возвращает бэкапы файла, отсортированные по времени (новые первые).
func ListBackups(path string) []BackupInfo {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	prefix := base + backupSuffix
	var out []BackupInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		full := filepath.Join(dir, e.Name())
		st, err := e.Info()
		if err != nil {
			continue
		}
		ts := parseBackupTime(e.Name(), prefix)
		if ts.IsZero() {
			ts = st.ModTime()
		}
		out = append(out, BackupInfo{Path: full, Time: ts, Size: st.Size()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out
}

func parseBackupTime(name, prefix string) time.Time {
	rest := strings.TrimPrefix(name, prefix)
	// Формат может иметь суффикс -NNN после времени.
	if len(rest) >= len(backupTimeFmt) {
		if t, err := time.Parse(backupTimeFmt, rest[:len(backupTimeFmt)]); err == nil {
			return t
		}
	}
	return time.Time{}
}

// RestoreBackup восстанавливает файл из бэкапа, предварительно сохранив текущее
// состояние в новый бэкап.
func RestoreBackup(path, backupPath string) error {
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		return fmt.Errorf("чтение бэкапа: %w", err)
	}
	if _, err := os.Stat(path); err == nil {
		if _, err := CreateBackup(path); err != nil {
			return fmt.Errorf("бэкап текущего состояния: %w", err)
		}
	}
	return atomicWrite(path, raw, 0o600)
}

// atomicWrite записывает данные через tmp -> Sync -> Rename.
func atomicWrite(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ocpool-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		// На Windows chmod частично игнорируется — не фатально.
		_ = err
	}
	return os.Rename(tmpName, path)
}
