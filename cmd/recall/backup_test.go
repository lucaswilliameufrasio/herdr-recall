package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"herdr-recall/internal/server"
)

func TestBackupCommandWritesBesideAStoppedDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := server.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateDevice("dev-cli", "mesa", "hash-dev-cli", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	called := false
	err = run(context.Background(), []string{"--backup", "--db", path}, t.TempDir(), "", &output, func(string, string) (net.Listener, error) {
		called = true
		return nil, nil
	}, processEnv{})
	if err != nil || called {
		t.Fatalf("backup: %v", err)
	}
	name := strings.TrimSpace(output.String())
	if !strings.HasPrefix(name, "recall-") || strings.Contains(name, "/") || strings.Contains(output.String(), dir) {
		t.Fatalf("saída %q", output.String())
	}
	info, err := os.Stat(filepath.Join(dir, "backups", name))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("arquivo da cópia")
	}
}

func TestBackupCommandRefusesALiveDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := server.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	called := false
	err = run(context.Background(), []string{"--backup", "--db", path}, t.TempDir(), "", &bytes.Buffer{}, func(string, string) (net.Listener, error) {
		called = true
		return nil, nil
	}, processEnv{})
	if err == nil || called || !strings.Contains(err.Error(), "outra instância") {
		t.Fatalf("backup ao vivo: %v", err)
	}
}

func TestBackupCommandLeavesAMissingDatabaseUntouched(t *testing.T) {
	home := t.TempDir()
	err := run(context.Background(), []string{"--backup", "--db", filepath.Join(home, "ausente.db")}, home, "", &bytes.Buffer{}, func(string, string) (net.Listener, error) {
		t.Fatal("listen")
		return nil, nil
	}, processEnv{})
	if err == nil || err.Error() != "banco ausente" {
		t.Fatalf("%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(home, ".local")); !os.IsNotExist(statErr) {
		t.Fatal("banco ausente criou diretório")
	}
}
