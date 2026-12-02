package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"herdr-recall/internal/server"
)

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Não foi possível iniciar o servidor.")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	setupToken, err := readSetupToken(os.Getenv("RECALL_SETUP_TOKEN"), os.Getenv("RECALL_SETUP_TOKEN_FILE"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "Não foi possível iniciar o servidor.")
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	if err := run(ctx, os.Args[1:], home, setupToken, versionOutput(os.Args[1:]), net.Listen, processEnv{
		Bind:           os.Getenv("RECALL_BIND"),
		AllowCleartext: os.Getenv("RECALL_ALLOW_CLEARTEXT") == "1",
		CookieSecure:   os.Getenv("RECALL_COOKIE_SECURE") == "1",
	}); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		if errors.Is(err, errVersion) {
			return
		}
		fmt.Fprintln(os.Stderr, "Não foi possível iniciar o servidor.")
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}

// processEnv carries deployment settings. Tests pass the zero value so a
// developer environment cannot change them.
type processEnv struct {
	Bind           string
	AllowCleartext bool
	CookieSecure   bool
}

// Filled by package-release.sh through -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

var errVersion = errors.New("versão")

func run(ctx context.Context, args []string, home, setupToken string, output io.Writer, listen func(string, string) (net.Listener, error), proc processEnv) error {
	flags := flag.NewFlagSet("herdr-recall-server", flag.ContinueOnError)
	flags.SetOutput(output)
	bindDefault := "127.0.0.1:8788"
	if proc.Bind != "" {
		bindDefault = proc.Bind
	}
	bind := flags.String("bind", bindDefault, "endereço do servidor; o padrão é loopback")
	database := flags.String("db", filepath.Join(home, ".local", "state", "herdr-recall-server", "server.db"), "arquivo SQLite privado")
	showVersion := flags.Bool("version", false, "mostra a versão e sai")
	allowCleartext := flags.Bool("allow-cleartext", proc.AllowCleartext, "aceita HTTP sem TLS fora de loopback, só numa rede privada atrás de proxy")
	cookieSecure := flags.Bool("cookie-secure", proc.CookieSecure, "marca o cookie de sessão como Secure")
	tlsCert := flags.String("tls-cert", "", "arquivo PEM do certificado do listener; exige --tls-key")
	tlsKey := flags.String("tls-key", "", "arquivo PEM da chave privada do listener; exige --tls-cert")
	check := flags.String("check", "", "consulta /healthz no loopback e sai; sem URL usa a porta do bind")
	backup := flags.Bool("backup", false, "grava uma cópia do banco parado ao lado dele e sai")
	if err := flags.Parse(normalizeCheck(args)); err != nil {
		return err
	}
	if *showVersion {
		fmt.Fprintln(output, "herdr-recall-server "+version)
		return errVersion
	}
	if *check != "" {
		if *backup || len(flags.Args()) != 0 {
			return errors.New("parâmetros inválidos")
		}
		target := *check
		if target == checkFromBind {
			var err error
			target, err = loopbackHealthURL(*bind)
			if err != nil {
				return err
			}
		}
		return checkHealth(ctx, target)
	}
	if *backup {
		if len(flags.Args()) != 0 || *database == "" {
			return errors.New("parâmetros inválidos")
		}
		return backupStopped(*database, output)
	}
	if len(flags.Args()) != 0 || *database == "" {
		return errors.New("parâmetros inválidos")
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		return errors.New("defina --tls-cert e --tls-key juntos")
	}
	tlsOn := *tlsCert != ""
	if tlsOn {
		if err := server.ValidateListenerCert(*tlsCert, *tlsKey); err != nil {
			return err
		}
	}
	if !loopbackBind(*bind) && !*allowCleartext && !tlsOn {
		return errors.New("bind fora de loopback exige --allow-cleartext")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dbPath, err := filepath.Abs(*database)
	if err != nil || strings.ContainsAny(dbPath, "?#%") {
		return errors.New("caminho do banco inválido")
	}
	listener, err := listen("tcp", *bind)
	if err != nil {
		return err
	}
	defer listener.Close()
	if !loopbackBind(listener.Addr().String()) && !*allowCleartext && !tlsOn {
		return errors.New("listener não é local")
	}
	if err := prepareDatabase(dbPath); err != nil {
		return err
	}
	store, err := server.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	handler := server.New(store, server.Options{
		Loopback:     loopbackBind(listener.Addr().String()),
		SetupToken:   setupToken,
		CookieSecure: *cookieSecure,
		TLS:          tlsOn,
		TLSCert:      *tlsCert,
		TLSKey:       *tlsKey,
	}).Handler()
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() {
		var serveErr error
		if tlsOn {
			serveErr = httpServer.ServeTLS(listener, *tlsCert, *tlsKey)
		} else {
			serveErr = httpServer.Serve(listener)
		}
		done <- serveErr
	}()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			_ = httpServer.Close()
			<-done
			return err
		}
		<-done
		return nil
	}
}

const checkFromBind = "\x00"

func normalizeCheck(args []string) []string {
	out := make([]string, 0, len(args)+1)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		if arg == "--check" {
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				out = append(out, "--check", checkFromBind)
				continue
			}
		}
		if arg == "--check=" {
			out = append(out, "--check", checkFromBind)
			continue
		}
		out = append(out, arg)
	}
	return out
}

func loopbackHealthURL(bind string) (string, error) {
	host, port, err := net.SplitHostPort(bind)
	if err != nil || port == "" {
		return "", errors.New("bind inválido para a checagem")
	}
	host = strings.Trim(host, "[]")
	switch strings.ToLower(host) {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	default:
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			host = "127.0.0.1"
		}
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

func checkHealth(ctx context.Context, raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" || parsed.Host == "" || parsed.User != nil {
		return errors.New("url de checagem inválida")
	}
	if parsed.Path != "/healthz" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("a checagem só consulta /healthz")
	}
	if !loopbackBind(parsed.Host) {
		return errors.New("a checagem só fala com loopback")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return errors.New("url de checagem inválida")
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirecionamento recusado")
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return errors.New("checagem sem resposta")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 32))
	if err != nil || response.StatusCode != http.StatusOK || string(body) != "ok" {
		return errors.New("checagem falhou")
	}
	return nil
}

func loopbackBind(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func readSetupToken(envValue, filePath string) (string, error) {
	if filePath == "" {
		return envValue, nil
	}
	if envValue != "" {
		return "", errors.New("defina o token de setup no arquivo ou na variável, não nos dois")
	}
	info, err := os.Lstat(filePath)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", errors.New("arquivo do token de setup inválido")
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("arquivo do token de setup não é privado")
	}
	raw, err := os.ReadFile(filePath)
	if err != nil {
		return "", errors.New("arquivo do token de setup inacessível")
	}
	token := strings.TrimRight(string(raw), "\n")
	if token == "" || strings.ContainsAny(token, "\r\n") || strings.TrimSpace(token) != token {
		return "", errors.New("arquivo do token de setup inválido")
	}
	return token, nil
}

func prepareDatabase(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err == nil {
		return file.Close()
	}
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("arquivo de banco não é privado")
	}
	return nil
}

// versionOutput sends --version and the backup file name to stdout, where
// scripts read them. Everything else keeps going to stderr.
func versionOutput(args []string) io.Writer {
	for _, arg := range args {
		if arg == "--version" || arg == "-version" || arg == "--backup" {
			return os.Stdout
		}
	}
	return os.Stderr
}

func backupStopped(database string, output io.Writer) error {
	dbPath, err := filepath.Abs(database)
	if err != nil || strings.ContainsAny(dbPath, "?#%") {
		return errors.New("caminho do banco inválido")
	}
	info, err := os.Lstat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("banco ausente")
	}
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return errors.New("arquivo de banco não é privado")
	}
	store, err := server.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()
	name, err := store.Backup(time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintln(output, name)
	return nil
}
