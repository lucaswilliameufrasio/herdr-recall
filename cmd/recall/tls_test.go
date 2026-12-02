package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTLSBindServesWithoutCleartextAndSetsSecureCookie(t *testing.T) {
	home := t.TempDir()
	certPath, keyPath, pool := writeRecallCert(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	listening := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{
			"--bind", "0.0.0.0:0",
			"--tls-cert", certPath,
			"--tls-key", keyPath,
		}, home, "setup-token-de-teste", io.Discard, func(network, addr string) (net.Listener, error) {
			listener, err := net.Listen(network, addr)
			if err != nil {
				return nil, err
			}
			listening <- listener.Addr().String()
			return listener, nil
		}, processEnv{})
	}()
	var bound string
	select {
	case bound = <-listening:
	case err := <-done:
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(bound)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
				RootCAs:    pool,
			},
		},
	}
	base := "https://127.0.0.1:" + port
	health, err := client.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(health.Body)
	_ = health.Body.Close()
	if err != nil || health.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatal("healthz TLS")
	}
	clear, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = clear.SetDeadline(time.Now().Add(time.Second))
	_, _ = clear.Write([]byte("GET /healthz HTTP/1.0\r\nHost: 127.0.0.1\r\n\r\n"))
	buf := make([]byte, 128)
	n, _ := clear.Read(buf)
	_ = clear.Close()
	if strings.Contains(strings.ToLower(string(buf[:n])), "200 ok") {
		t.Fatal("healthz em claro")
	}
	setupReq, err := http.NewRequest(http.MethodPost, base+"/acesso/setup", strings.NewReader(`{"password":"senha-de-teste-12"}`))
	if err != nil {
		t.Fatal(err)
	}
	setupReq.Header.Set("Content-Type", "application/json")
	setupReq.Header.Set("X-Setup-Token", "setup-token-de-teste")
	setup, err := client.Do(setupReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = setup.Body.Close()
	if setup.StatusCode != http.StatusCreated {
		t.Fatalf("setup %d", setup.StatusCode)
	}
	loginReq, err := http.NewRequest(http.MethodPost, base+"/acesso/entrar", strings.NewReader(`{"password":"senha-de-teste-12"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginReq.Header.Set("Content-Type", "application/json")
	login, err := client.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = login.Body.Close()
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login %d", login.StatusCode)
	}
	cookie := strings.ToLower(login.Header.Get("Set-Cookie"))
	for _, part := range []string{"secure", "httponly", "samesite=strict"} {
		if !strings.Contains(cookie, part) {
			t.Fatalf("cookie sem %s", part)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("servidor não encerrou: %v", err)
	}
}

func TestTLSPairIsRequiredBeforeTheDatabase(t *testing.T) {
	home := t.TempDir()
	certPath, keyPath, _ := writeRecallCert(t)
	called := false
	listen := func(string, string) (net.Listener, error) {
		called = true
		return nil, nil
	}
	err := run(context.Background(), []string{"--tls-cert", certPath}, home, "", io.Discard, listen, processEnv{})
	if err == nil || called || err.Error() != "defina --tls-cert e --tls-key juntos" {
		t.Fatal("par incompleto")
	}
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"--tls-cert", certPath, "--tls-key", keyPath}, home, "", io.Discard, listen, processEnv{})
	if err == nil || called || err.Error() != "chave TLS não é privada" {
		t.Fatal("chave aberta")
	}
	marker := "MARCADOR-SECRETO-CHAVE-TLS"
	badKey := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(badKey, []byte("-----BEGIN PRIVATE KEY-----\n"+marker+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"--tls-cert", certPath, "--tls-key", badKey}, home, "", io.Discard, listen, processEnv{})
	if err == nil || called || err.Error() != "certificado TLS inválido" || strings.Contains(err.Error(), marker) {
		t.Fatal("mensagem vazou a chave")
	}
	link := filepath.Join(filepath.Dir(badKey), "link.pem")
	if err := os.WriteFile(badKey, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(badKey, link); err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"--tls-cert", certPath, "--tls-key", link}, home, "", io.Discard, listen, processEnv{})
	if err == nil || called || err.Error() != "chave TLS inválida" {
		t.Fatal("symlink aceito")
	}
	if _, statErr := os.Stat(filepath.Join(home, ".local")); !os.IsNotExist(statErr) {
		t.Fatal("TLS inválido tocou o diretório de dados")
	}
}

func writeRecallCert(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("pool")
	}
	return certPath, keyPath, pool
}
