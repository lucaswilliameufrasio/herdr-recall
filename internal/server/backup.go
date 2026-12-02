package server

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var backupNamePattern = regexp.MustCompile(`^recall-[0-9]{8}T[0-9]{6}\.[0-9]{9}Z\.db$`)

// Backup writes a consistent copy beside the database, under backups/.
// The result is the file name only. The caller does not choose the path.
func (s *Store) Backup(now time.Time) (string, error) {
	if s == nil || s.path == "" || s.db == nil {
		return "", errors.New("não foi possível gravar a cópia")
	}
	name := now.UTC().Format("recall-20060102T150405.000000000Z.db")
	if !backupNamePattern.MatchString(name) {
		return "", errors.New("não foi possível gravar a cópia")
	}
	abs, err := filepath.Abs(s.path)
	if err != nil {
		return "", errors.New("não foi possível gravar a cópia")
	}
	dir := filepath.Join(filepath.Dir(abs), "backups")
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return "", errors.New("não foi possível gravar a cópia")
		}
	} else if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("não foi possível gravar a cópia")
	}
	dest := filepath.Join(dir, name)
	if filepath.Base(dest) != name || !strings.HasPrefix(dest, dir+string(os.PathSeparator)) {
		return "", errors.New("não foi possível gravar a cópia")
	}
	quoted, ok := quoteSQLPath(dest)
	if !ok {
		return "", errors.New("não foi possível gravar a cópia")
	}
	if _, err := os.Lstat(dest); err == nil || !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("não foi possível gravar a cópia")
	}
	if _, err := s.db.Exec(`VACUUM INTO ` + quoted); err != nil {
		_ = os.Remove(dest)
		return "", errors.New("não foi possível gravar a cópia")
	}
	if err := os.Chmod(dest, 0o600); err != nil {
		_ = os.Remove(dest)
		return "", errors.New("não foi possível gravar a cópia")
	}
	written, err := os.Lstat(dest)
	if err != nil || written.Mode()&os.ModeSymlink != 0 || !written.Mode().IsRegular() || written.Mode().Perm()&0o077 != 0 {
		_ = os.Remove(dest)
		return "", errors.New("não foi possível gravar a cópia")
	}
	return name, nil
}

func quoteSQLPath(path string) (string, bool) {
	if path == "" || strings.ContainsAny(path, "\x00\r\n") {
		return "", false
	}
	return "'" + strings.ReplaceAll(path, "'", "''") + "'", true
}
