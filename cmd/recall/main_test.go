package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServerStartsWithPrivateDatabaseAndShutsDown(t *testing.T) {
	home := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listening := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, nil, home, "", io.Discard, func(network, addr string) (net.Listener, error) {
			close(listening)
			return listener, nil
		}, processEnv{})
	}()
	<-listening
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get("http://" + listener.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatal("healthz indisponível")
	}
	path := filepath.Join(home, ".local", "state", "herdr-recall-server", "server.db")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("banco não foi criado com modo privado")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("servidor não encerrou: %v", err)
	}
}

func TestServerRejectsPublicBindBeforeOpeningDatabase(t *testing.T) {
	home := t.TempDir()
	called := false
	err := run(context.Background(), []string{"--bind", "0.0.0.0:8788"}, home, "", io.Discard, func(string, string) (net.Listener, error) {
		called = true
		return nil, nil
	}, processEnv{})
	if err == nil || called {
		t.Fatal("bind público foi aceito")
	}
	if _, err := os.Stat(filepath.Join(home, ".local")); !os.IsNotExist(err) {
		t.Fatal("bind público tocou o diretório de dados")
	}
}

func TestCleartextBindServesOnlyWithTheFlagAndClosesSetup(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listening := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"--bind", "0.0.0.0:0", "--allow-cleartext"}, home, "", io.Discard, func(network, addr string) (net.Listener, error) {
			listener, err := net.Listen(network, addr)
			if err != nil {
				return nil, err
			}
			listening <- listener.Addr().String()
			return listener, nil
		}, processEnv{})
	}()
	var addr string
	select {
	case addr = <-listening:
	case err := <-done:
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	health, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(health.Body)
	_ = health.Body.Close()
	if err != nil || health.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatal("healthz indisponível")
	}
	setup, err := client.Post("http://"+addr+"/acesso/setup", "application/json", strings.NewReader(`{"password":"senha-de-teste-12"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = setup.Body.Close()
	if setup.StatusCode != http.StatusForbidden {
		t.Fatalf("setup público %d", setup.StatusCode)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("servidor não encerrou: %v", err)
	}
}

func TestSetupTokenFileStaysOutOfTheError(t *testing.T) {
	dir := t.TempDir()
	missing, err := readSetupToken("", filepath.Join(dir, "ausente"))
	if err != nil || missing != "" {
		t.Fatal("arquivo ausente")
	}
	path := filepath.Join(dir, "setup-token")
	if err := os.WriteFile(path, []byte("token-de-teste\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readSetupToken("", path)
	if err != nil || got != "token-de-teste" {
		t.Fatal("leitura do arquivo")
	}
	if _, err := readSetupToken("outro", path); err == nil {
		t.Fatal("arquivo e variável juntos")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readSetupToken("", path); err == nil {
		t.Fatal("arquivo aberto para outros")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readSetupToken("", link); err == nil {
		t.Fatal("symlink aceito")
	}
}

func TestCheckWithoutURLUsesTheBindPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
	})
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"--check"}, t.TempDir(), "", io.Discard, nil, processEnv{Bind: "0.0.0.0:" + port})
	if err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"--check"}, t.TempDir(), "", io.Discard, nil, processEnv{Bind: "10.1.2.3:" + port})
	if err != nil {
		t.Fatal(err)
	}
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), []string{"--check"}, t.TempDir(), "", io.Discard, nil, processEnv{Bind: "0.0.0.0:" + port}); err == nil {
		t.Fatal("checagem passou sem listener")
	}
}

func TestCheckTalksOnlyToLoopbackHealth(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		_ = server.Close()
	})
	if err := checkHealth(context.Background(), "http://"+listener.Addr().String()+"/healthz"); err != nil {
		t.Fatal(err)
	}
	if err := checkHealth(context.Background(), "http://example.com/healthz"); err == nil {
		t.Fatal("checagem saiu do loopback")
	}
	if err := checkHealth(context.Background(), "http://"+listener.Addr().String()+"/acesso/setup"); err == nil {
		t.Fatal("checagem saiu de /healthz")
	}
}

func TestDatabaseRefusesInsecureExistingFileWithoutChangingIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.db")
	if err := os.WriteFile(path, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := prepareDatabase(path); err == nil {
		t.Fatal("banco acessível por outros usuários foi aceito")
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != "existing" {
		t.Fatal("banco existente foi alterado")
	}
}

func TestDatabaseRefusesSymlinkWithoutChangingTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "other")
	if err := os.WriteFile(target, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "server.db")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := prepareDatabase(link); err == nil {
		t.Fatal("symlink foi aceito")
	}
	body, err := os.ReadFile(target)
	if err != nil || string(body) != "existing" {
		t.Fatal("arquivo de destino foi alterado")
	}
}
