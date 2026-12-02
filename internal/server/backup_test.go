package server

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupCopiesCommittedRowsBesideTheDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "o'brian")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store := openAt(t, filepath.Join(dir, "server.db"))
	mustDevice(t, store, "dev-backup", at(10))
	name, err := store.Backup(at(10))
	if err != nil {
		t.Fatal(err)
	}
	if name != "recall-20261113T001000.000000000Z.db" || strings.Contains(name, "/") || strings.Contains(name, dir) {
		t.Fatalf("nome %s", name)
	}
	dest := filepath.Join(dir, "backups", name)
	info, err := os.Lstat(dest)
	if err != nil || info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
		t.Fatal("cópia sem modo privado")
	}
	copied, err := sql.Open("sqlite", "file:"+dest+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	var got string
	if err := copied.QueryRow(`SELECT name FROM devices WHERE id = ?`, "dev-backup").Scan(&got); err != nil || got != "mesa" {
		t.Fatal("cópia sem a linha")
	}
	if _, err := store.Backup(at(10)); err == nil {
		t.Fatal("segunda cópia no mesmo instante")
	}
	again, err := os.Lstat(dest)
	if err != nil || again.Size() != info.Size() {
		t.Fatal("a primeira cópia foi substituída")
	}
	if count(t, store, `SELECT COUNT(*) FROM devices WHERE id='dev-backup'`) != 1 {
		t.Fatal("o banco original mudou")
	}
}

func TestBackupRefusesALinkedDirectory(t *testing.T) {
	store := openStore(t)
	mustDevice(t, store, "dev-backup", at(1))
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(filepath.Dir(store.path), "backups")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Backup(at(1)); err == nil {
		t.Fatal("symlink aceito")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("arquivo fora do diretório")
	}
}

func TestBackupEndpointReturnsTheNameAndIgnoresAClientPath(t *testing.T) {
	h := newHarness(t, Options{Loopback: true})
	h.setupOperator(t)
	cookie, csrf := h.login(t)
	outside := filepath.Join(t.TempDir(), "escapou.db")
	denied := h.call(http.MethodPost, "/copias", []byte(`{"path":"`+outside+`"}`), cookieHeader(cookie))
	mustCode(t, denied, statusForbidden, codeForbidden)
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatal("caminho do cliente foi criado")
	}
	body := []byte(`{"path":"` + outside + `"}`)
	created := h.call(http.MethodPost, "/copias", body, h.operatorHeader(cookie, csrf))
	var payload struct {
		File string `json:"file"`
	}
	mustJSON(t, created, statusCreated, &payload)
	if payload.File != "recall-20261113T001000.000000000Z.db" || strings.Contains(payload.File, "/") || strings.Contains(created.Body.String(), filepath.Dir(h.store.path)) {
		t.Fatal("resposta revelou caminho")
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Fatal("caminho do cliente foi criado")
	}
	info, err := os.Stat(filepath.Join(filepath.Dir(h.store.path), "backups", payload.File))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("arquivo da cópia")
	}
	h.clock.at = at(11)
	formHeader := cookieHeader(cookie)
	formHeader.Set("Content-Type", "application/x-www-form-urlencoded")
	form := h.call(http.MethodPost, "/copias", []byte("csrf="+csrf+"&path="+outside), formHeader)
	if form.Code != statusCreated || !strings.Contains(form.Body.String(), "recall-20261113T001100.000000000Z.db") || !strings.Contains(form.Body.String(), "mesmo disco") || strings.Contains(form.Body.String(), filepath.Dir(h.store.path)) {
		t.Fatal("página da cópia")
	}
}
