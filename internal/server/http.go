package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"herdr-recall/internal/contract"
	"herdr-recall/internal/web"

	"golang.org/x/crypto/bcrypt"
)

const (
	snapshotMax = 256 << 10
	smallMax    = 4 << 10
)

const setupForm = `<!DOCTYPE html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="stylesheet" href="/assets/tokens.css">
<link rel="stylesheet" href="/assets/components.css">
<main class="shell">
<form method="post" action="/acesso/setup">
<label>Senha <input name="password" type="password" autocomplete="new-password" autofocus required></label>
<label>Confirmar senha <input name="password_confirmation" type="password" autocomplete="new-password" required></label>
<button class="button-secondary" type="submit">Criar</button>
</form>
</main>
`

const setupTokenField = `<label>Token de setup <input name="setup_token" type="password" autocomplete="off" required></label>
`

const loginForm = `<!DOCTYPE html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="stylesheet" href="/assets/tokens.css">
<link rel="stylesheet" href="/assets/components.css">
<main class="shell">
<form method="post" action="/acesso/entrar">
<label>Senha <input name="password" type="password" autocomplete="current-password" autofocus></label>
<button class="button-secondary" type="submit">Entrar</button>
</form>
</main>
`

// Options configures one process. Loopback is the bind, not the client.
// CookieSecure marks the session cookie Secure when TLS ends at a proxy.
// The process still ignores proxy headers. AccessLog receives one JSON line
// per request. Nil writes to stdout.
type Options struct {
	Now          func() time.Time
	SetupToken   string
	Loopback     bool
	TLS          bool
	TLSCert      string
	TLSKey       string
	CookieSecure bool
	AccessLog    io.Writer
}

// Server is the listener.
type Server struct {
	store        *Store
	nowFn        func() time.Time
	setupToken   string
	loopback     bool
	tls          bool
	tlsCert      string
	tlsKey       string
	cookieSecure bool
	accessOut    io.Writer
	accessMu     sync.Mutex
	handler      http.Handler
}

// New builds the routes. It does not bind a port.
func New(store *Store, opt Options) *Server {
	if opt.Now == nil {
		opt.Now = time.Now
	}
	server := &Server{
		store:        store,
		nowFn:        opt.Now,
		setupToken:   opt.SetupToken,
		loopback:     opt.Loopback,
		tls:          opt.TLS,
		tlsCert:      opt.TLSCert,
		tlsKey:       opt.TLSKey,
		cookieSecure: opt.CookieSecure,
		accessOut:    opt.AccessLog,
	}
	server.handler = server.routes()
	return server
}

// Handler is the API used by tests and by Listen.
func (s *Server) Handler() http.Handler {
	return s.handler
}

// Listen refuses a public address when TLS is off. It does not trust proxy headers.
// TLS serves only when both certificate paths were set and the key is private.
func (s *Server) Listen(addr string) error {
	if err := refuseBind(addr, s.tls); err != nil {
		return err
	}
	s.loopback = loopbackAddr(addr)
	if s.tls {
		if err := ValidateListenerCert(s.tlsCert, s.tlsKey); err != nil {
			return err
		}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.serve(listener)
}

func (s *Server) serve(listener net.Listener) error {
	httpServer := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if s.tls {
		return httpServer.ServeTLS(listener, s.tlsCert, s.tlsKey)
	}
	return httpServer.Serve(listener)
}

func refuseBind(addr string, tlsOn bool) error {
	if tlsOn || loopbackAddr(addr) {
		return nil
	}
	return fmt.Errorf("fora de loopback sem TLS")
}

func loopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

func (s *Server) now() time.Time {
	return s.nowFn()
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /acesso/setup", s.setupGet)
	mux.HandleFunc("POST /acesso/setup", s.setupPost)
	mux.HandleFunc("GET /acesso/entrar", s.loginGet)
	mux.HandleFunc("POST /acesso/entrar", s.loginPost)
	mux.HandleFunc("POST /acesso/sair", s.logout)
	mux.HandleFunc("GET /assets/{name}", s.asset)
	mux.HandleFunc("GET /", s.home)
	mux.HandleFunc("POST /maquinas/codigo", s.createCode)
	mux.HandleFunc("POST /copias", s.backupCopy)
	mux.HandleFunc("GET /maquinas/{id}", s.machine)
	mux.HandleFunc("POST /maquinas/{id}/restaurar", s.queueRestore)
	mux.HandleFunc("POST /maquinas/{id}/revogar", s.revoke)
	mux.HandleFunc("POST /v1/devices", s.enroll)
	mux.HandleFunc("POST /v1/snapshots", s.snapshot)
	mux.HandleFunc("POST /v1/presence", s.presence)
	mux.HandleFunc("POST /v1/diagnostics", s.diagnostics)
	mux.HandleFunc("GET /v1/restores", s.listRestores)
	mux.HandleFunc("POST /v1/restores/{id}", s.finishRestore)
	mux.HandleFunc("GET /v1/device", s.showDevice)
	return s.logAccess(mux)
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "ok")
}

func (s *Server) setupPage(alert string) string {
	form := setupForm
	if s.setupToken != "" {
		form = strings.Replace(form, "<button", setupTokenField+"<button", 1)
	}
	if alert != "" {
		form = strings.Replace(form, "</form>", alert+"</form>", 1)
	}
	return form
}

func (s *Server) setupOpen(w http.ResponseWriter) bool {
	if s.setupToken == "" && !s.loopback {
		writeError(w, statusForbidden, codeForbidden, nil)
		return false
	}
	return true
}

func (s *Server) setupGet(w http.ResponseWriter, r *http.Request) {
	if !s.setupOpen(w) {
		return
	}
	if s.setupToken != "" && !fixedEqual(r.Header.Get("X-Setup-Token"), s.setupToken) {
		writeHTML(w, http.StatusOK, s.setupPage(""))
		return
	}
	_, exists, err := s.store.OperatorHash()
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	if exists {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	writeHTML(w, http.StatusOK, s.setupPage(""))
}

func (s *Server) setupPost(w http.ResponseWriter, r *http.Request) {
	if !s.setupOpen(w) {
		return
	}
	raw, ok := readLimited(w, r, smallMax)
	if !ok {
		return
	}
	if s.setupToken != "" && !s.presentedSetupToken(r, raw) {
		writeError(w, statusForbidden, codeForbidden, nil)
		return
	}
	password, ok := s.passwordFrom(w, r, raw, true)
	if !ok {
		return
	}
	if message, bad := passwordProblem(password); bad {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			writeHTML(w, StatusUnprocessable, s.setupPage(`<p role="alert">`+message+`</p>`))
			return
		}
		writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
			Field:   "password",
			Message: message,
		}})
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	created, err := s.store.CreateOperator(string(hash), s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	if !created {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		writeHTML(w, statusCreated, `<!DOCTYPE html><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><link rel="stylesheet" href="/assets/tokens.css"><link rel="stylesheet" href="/assets/components.css"><main class="shell"><p>Operador criado.</p><p><a href="/acesso/entrar">Entrar</a></p></main>`)
		return
	}
	w.WriteHeader(statusCreated)
}

func (s *Server) loginGet(w http.ResponseWriter, _ *http.Request) {
	writeHTML(w, http.StatusOK, loginForm)
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request) {
	password, ok := s.readPassword(w, r, false)
	if !ok {
		return
	}
	hash, exists, err := s.store.OperatorHash()
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	var match bool
	if exists {
		match = bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
	} else {
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash(), []byte(password))
	}
	if !match {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
			form := strings.Replace(loginForm, `autocomplete="current-password"`, `autocomplete="current-password" aria-invalid="true" aria-describedby="login-error"`, 1)
			form = strings.Replace(form, "</form>", `<p id="login-error" role="alert">Senha não confere.</p></form>`, 1)
			writeHTML(w, statusUnauthorized, form)
			return
		}
		writeError(w, statusUnauthorized, codeUnauthorized, nil)
		return
	}
	raw, err := randomHex(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	csrf, err := randomHex(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	if err := s.store.OpenSession(hashSecret(raw), csrf, s.now()); err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	s.setCookie(w, raw, sessionMaxAge)
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"csrf": csrf})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	hash, csrf, ok := s.operator(w, r)
	if !ok {
		return
	}
	if !s.requireCSRF(w, r, csrf) {
		return
	}
	if err := s.store.DeleteSession(hash); err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	s.setCookie(w, "", -1)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/acesso/entrar", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) asset(w http.ResponseWriter, r *http.Request) {
	body, contentType, err := web.Asset(r.PathValue("name"))
	if err != nil {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	_, csrf, ok := s.operator(w, r)
	if !ok {
		return
	}
	machines, err := s.store.panelMachines(s.now())
	if err != nil {
		s.panelError(w, csrf)
		return
	}
	var buf bytes.Buffer
	if err := web.RenderMachinesPage(&buf, csrf, machines); err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) backupCopy(w http.ResponseWriter, r *http.Request) {
	_, csrf, ok := s.operator(w, r)
	if !ok {
		return
	}
	if !s.requireCSRF(w, r, csrf) {
		return
	}
	name, err := s.store.Backup(s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		var buf bytes.Buffer
		if err := web.RenderBackup(&buf, csrf, name); err != nil {
			s.panelError(w, csrf)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(statusCreated)
		_, _ = w.Write(buf.Bytes())
		return
	}
	writeJSON(w, statusCreated, map[string]string{"file": name})
}

func (s *Server) createCode(w http.ResponseWriter, r *http.Request) {
	_, csrf, ok := s.operator(w, r)
	if !ok {
		return
	}
	if !s.requireCSRF(w, r, csrf) {
		return
	}
	raw, err := enrollmentCode()
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	expires, limited, err := s.store.CreateEnrollmentCode(hashSecret(raw), s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	if limited {
		writeError(w, statusTooMany, codeRateLimited, nil)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		var buf bytes.Buffer
		if err := web.RenderEnrollmentCode(&buf, csrf, raw, expires); err != nil {
			s.panelError(w, csrf)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(statusCreated)
		_, _ = w.Write(buf.Bytes())
		return
	}
	writeJSON(w, statusCreated, map[string]string{
		"code":       raw,
		"expires_at": expires,
	})
}

func (s *Server) machine(w http.ResponseWriter, r *http.Request) {
	_, csrf, ok := s.operator(w, r)
	if !ok {
		return
	}
	detail, found, err := s.store.panelDetail(r.PathValue("id"), r.URL.Query().Get("boot"), s.now())
	if err != nil {
		s.panelError(w, csrf)
		return
	}
	if !found {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	noteAccess(r, r.PathValue("id"), "", "")
	var buf bytes.Buffer
	detail.CSRF = csrf
	if err := web.RenderDetailPage(&buf, csrf, detail); err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) panelError(w http.ResponseWriter, csrf string) {
	var buf bytes.Buffer
	if err := web.RenderErrorPage(&buf, csrf); err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	_, csrf, ok := s.operator(w, r)
	if !ok {
		return
	}
	if !s.requireCSRF(w, r, csrf) {
		return
	}
	found, err := s.store.RevokeDevice(r.PathValue("id"), s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	if !found {
		writeError(w, statusNotFound, codeNotFound, nil)
		return
	}
	noteAccess(r, r.PathValue("id"), "", "")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) enroll(w http.ResponseWriter, r *http.Request) {
	raw, ok := readLimited(w, r, smallMax)
	if !ok {
		return
	}
	var body struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if err := decodeObject(raw, &body); err != nil {
		writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
			Field:   "body",
			Message: "json inválido",
		}})
		return
	}
	var fields []contract.FieldError
	if len(body.Code) < 8 || len(body.Code) > 120 {
		fields = append(fields, contract.FieldError{Field: "code", Message: "Código inválido."})
	}
	if !validDeviceName(body.Name) {
		fields = append(fields, contract.FieldError{Field: "name", Message: "Nome inválido."})
	}
	if len(fields) > 0 {
		writeError(w, StatusUnprocessable, codeInvalidParams, fields)
		return
	}
	token, err := randomHex(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	id, err := randomHex(16)
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	name := strings.TrimSpace(body.Name)
	outcome, err := s.store.ExchangeEnrollment(hashSecret(body.Code), id, name, hashSecret(token), s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	if outcome.Status != statusCreated {
		writeError(w, outcome.Status, outcome.Code, nil)
		return
	}
	noteAccess(r, id, "", "")
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, statusCreated, map[string]string{
		"device_id": id,
		"token":     token,
		"name":      name,
	})
}

func (s *Server) snapshot(w http.ResponseWriter, r *http.Request) {
	device, ok := s.authorizeDevice(w, r)
	if !ok {
		return
	}
	raw, ok := readLimited(w, r, snapshotMax)
	if !ok {
		return
	}
	snap, err := contract.ValidateSnapshot(raw)
	if err != nil {
		writeError(w, StatusUnprocessable, codeInvalidParams, validationFields(err))
		return
	}
	noteAccess(r, "", snap.SnapshotID, snap.BootID)
	outcome, err := s.store.IngestSnapshot(device.ID, raw, s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	writeOutcome(w, outcome)
}

func (s *Server) presence(w http.ResponseWriter, r *http.Request) {
	device, ok := s.authorizeDevice(w, r)
	if !ok {
		return
	}
	raw, ok := readLimited(w, r, smallMax)
	if !ok {
		return
	}
	presence, err := contract.ValidatePresence(raw)
	if err != nil {
		writeError(w, StatusUnprocessable, codeInvalidParams, validationFields(err))
		return
	}
	noteAccess(r, "", "", presence.BootID)
	outcome, err := s.store.IngestPresence(device.ID, raw, s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return
	}
	writeOutcome(w, outcome)
}

func (s *Server) showDevice(w http.ResponseWriter, r *http.Request) {
	device, ok := s.authorizeDevice(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"id":         device.ID,
		"name":       device.Name,
		"created_at": device.CreatedAt,
	})
}

func (s *Server) presentedSetupToken(r *http.Request, raw []byte) bool {
	if fixedEqual(r.Header.Get("X-Setup-Token"), s.setupToken) {
		return true
	}
	media := r.Header.Get("Content-Type")
	trimmed := bytes.TrimSpace(raw)
	if strings.Contains(media, "json") || (len(trimmed) > 0 && trimmed[0] == '{') {
		return false
	}
	values, err := url.ParseQuery(string(raw))
	if err != nil {
		return false
	}
	return fixedEqual(values.Get("setup_token"), s.setupToken)
}

func (s *Server) operator(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil || cookie.Value == "" {
		writeError(w, statusUnauthorized, codeUnauthorized, nil)
		return "", "", false
	}
	hash := hashSecret(cookie.Value)
	csrf, ok, err := s.store.LookupSession(hash, s.now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return "", "", false
	}
	if !ok {
		writeError(w, statusUnauthorized, codeUnauthorized, nil)
		return "", "", false
	}
	return hash, csrf, true
}

func (s *Server) requireCSRF(w http.ResponseWriter, r *http.Request, want string) bool {
	got := r.Header.Get("X-CSRF-Token")
	if got == "" {
		if err := r.ParseForm(); err != nil {
			writeError(w, statusForbidden, codeForbidden, nil)
			return false
		}
		got = r.PostFormValue("csrf")
	}
	if !fixedEqual(got, want) {
		writeError(w, statusForbidden, codeForbidden, nil)
		return false
	}
	return true
}

func (s *Server) authorizeDevice(w http.ResponseWriter, r *http.Request) (deviceIdentity, bool) {
	raw := bearer(r)
	if raw == "" {
		writeError(w, statusUnauthorized, codeUnauthorized, nil)
		return deviceIdentity{}, false
	}
	device, found, err := s.store.DeviceByToken(hashSecret(raw))
	if err != nil {
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
		return deviceIdentity{}, false
	}
	if !found {
		writeError(w, statusUnauthorized, codeUnauthorized, nil)
		return deviceIdentity{}, false
	}
	if device.Revoked {
		writeError(w, statusUnauthorized, codeDeviceRevoked, nil)
		return deviceIdentity{}, false
	}
	noteAccess(r, device.ID, "", "")
	return device, true
}

func (s *Server) setCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   s.tls || s.cookieSecure,
		MaxAge:   maxAge,
	})
}

func (s *Server) readPassword(w http.ResponseWriter, r *http.Request, confirm bool) (string, bool) {
	raw, ok := readLimited(w, r, smallMax)
	if !ok {
		return "", false
	}
	return s.passwordFrom(w, r, raw, confirm)
}

func (s *Server) passwordFrom(w http.ResponseWriter, r *http.Request, raw []byte, confirm bool) (string, bool) {
	media := r.Header.Get("Content-Type")
	trimmed := bytes.TrimSpace(raw)
	if strings.Contains(media, "json") || (len(trimmed) > 0 && trimmed[0] == '{') {
		var body struct {
			Password string `json:"password"`
		}
		if err := decodeObject(raw, &body); err != nil {
			writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
				Field:   "body",
				Message: "json inválido",
			}})
			return "", false
		}
		return body.Password, true
	}
	values, err := url.ParseQuery(string(raw))
	if err != nil {
		writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
			Field:   "body",
			Message: "json inválido",
		}})
		return "", false
	}
	if confirm && values.Has("password_confirmation") && values.Get("password") != values.Get("password_confirmation") {
		form := s.setupPage("")
		form = strings.Replace(form, `name="password_confirmation"`, `name="password_confirmation" aria-invalid="true" aria-describedby="confirmation-error"`, 1)
		form = strings.Replace(form, "</form>", `<p id="confirmation-error" role="alert">As senhas não conferem.</p></form>`, 1)
		writeHTML(w, StatusUnprocessable, form)
		return "", false
	}
	return values.Get("password"), true
}

func passwordProblem(password string) (string, bool) {
	if utf8.RuneCountInString(password) < passwordMinRunes {
		return "A senha precisa de 12 caracteres.", true
	}
	if len(password) > passwordMaxBytes {
		return "A senha passa de 72 bytes.", true
	}
	return "", false
}

func bearer(r *http.Request) string {
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, prefix))
}

func readLimited(w http.ResponseWriter, r *http.Request, max int64) ([]byte, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, max)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, statusPayload, codePayloadTooLarge, nil)
			return nil, false
		}
		writeError(w, StatusUnprocessable, codeInvalidParams, []contract.FieldError{{
			Field:   "body",
			Message: "json inválido",
		}})
		return nil, false
	}
	return raw, true
}

func decodeObject(raw []byte, dest any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("json extra")
	}
	return nil
}

func validationFields(err error) []contract.FieldError {
	var validation *contract.ValidationError
	if errors.As(err, &validation) {
		return validation.Fields
	}
	return []contract.FieldError{{Field: "body", Message: "json inválido"}}
}

func writeOutcome(w http.ResponseWriter, outcome Outcome) {
	switch outcome.Status {
	case StatusOK:
		w.WriteHeader(StatusOK)
	case StatusConflict:
		code := outcome.Code
		if code == "" {
			code = CodeSnapshotConflict
		}
		writeError(w, StatusConflict, code, nil)
	case StatusUnprocessable:
		writeError(w, StatusUnprocessable, codeInvalidParams, nil)
	default:
		writeError(w, http.StatusInternalServerError, codeUnexpected, nil)
	}
}

type errorBody struct {
	Error  string      `json:"error"`
	Fields []fieldBody `json:"fields,omitempty"`
}

type fieldBody struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code string, fields []contract.FieldError) {
	body := errorBody{Error: code}
	if len(fields) > 0 {
		body.Fields = make([]fieldBody, 0, len(fields))
		for _, field := range fields {
			body.Fields = append(body.Fields, fieldBody{Field: field.Field, Message: field.Message})
		}
	}
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(body); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"UNEXPECTED_ERROR"}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func writeHTML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

var (
	dummyOnce sync.Once
	dummyHash []byte
)

func dummyPasswordHash() []byte {
	dummyOnce.Do(func() {
		hash, err := bcrypt.GenerateFromPassword([]byte("not-the-operator"), bcryptCost)
		if err != nil {
			panic(err)
		}
		dummyHash = hash
	})
	return dummyHash
}
