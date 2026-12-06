package server

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiagnosticsAuthorizationOrderingAndFreshness(t *testing.T) {
	h := newHarness(t, Options{Loopback: true})
	h.setupOperator(t)
	cookie, csrf := h.login(t)
	code, _ := h.issueCode(t, cookie, csrf)
	id, token, _ := h.enroll(t, code, "Mesa")
	body := []byte(`{"observed_at":"2026-11-13T00:09:00.000000000Z","pending_count":3,"conflict_count":1}`)
	denied := h.call(http.MethodPost, "/v1/diagnostics", body, jsonHeader(cookieHeader(cookie)))
	mustCode(t, denied, statusUnauthorized, codeUnauthorized)
	report := h.call(http.MethodPost, "/v1/diagnostics", body, jsonHeader(bearerHeader(token)))
	if report.Code != http.StatusNoContent {
		t.Fatalf("relato: %d", report.Code)
	}
	older := []byte(`{"observed_at":"2026-11-13T00:08:00.000000000Z","pending_count":0,"conflict_count":0}`)
	outdated := h.call(http.MethodPost, "/v1/diagnostics", older, jsonHeader(bearerHeader(token)))
	mustCode(t, outdated, http.StatusConflict, "DIAGNOSTIC_OUTDATED")
	page := h.call(http.MethodGet, "/maquinas/"+id, nil, cookieHeader(cookie))
	if !strings.Contains(page.Body.String(), "Recente: 3 itens pendentes, 1 em quarentena") {
		t.Fatal("contagens reais recentes ausentes")
	}
	h.clock.at = h.clock.at.Add(5 * time.Minute)
	page = h.call(http.MethodGet, "/maquinas/"+id, nil, cookieHeader(cookie))
	if !strings.Contains(page.Body.String(), "Antigo ou relógio divergente: 3 itens pendentes") {
		t.Fatal("relato antigo apresentado como atual")
	}
	invalid := []byte(`{"observed_at":"2026-11-13T00:09:00.000000000Z","pending_count":-1,"conflict_count":0}`)
	mustCode(t, h.call(http.MethodPost, "/v1/diagnostics", invalid, jsonHeader(bearerHeader(token))), StatusUnprocessable, codeInvalidParams)
}

func TestMigrationV1PreservesExistingData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaV1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO devices (id,name,token_hash,created_at) VALUES ('old','Mesa','hash','2026-11-13T00:00:00.000000000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if count(t, store, `SELECT COUNT(*) FROM devices WHERE id='old'`) != 1 {
		t.Fatal("migração perdeu máquina")
	}
	var version int
	if err := store.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 4 {
		t.Fatal("versão não migrada")
	}
	var table string
	if err := store.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'agent_diagnostics'`).Scan(&table); err != nil {
		t.Fatal("diagnóstico sumiu")
	}
	if err := store.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'restore_requests'`).Scan(&table); err != nil {
		t.Fatal("restauração ausente")
	}
}

func TestDiagnosticsDeskHiddenAppearsOnThePanel(t *testing.T) {
	h := newHarness(t, Options{Loopback: true})
	h.setupOperator(t)
	cookie, csrf := h.login(t)
	code, _ := h.issueCode(t, cookie, csrf)
	id, token, _ := h.enroll(t, code, "Mesa")
	body := []byte(`{"observed_at":"2026-11-13T00:09:00.000000000Z","pending_count":3,"conflict_count":1,"desk_hidden":2}`)
	report := h.call(http.MethodPost, "/v1/diagnostics", body, jsonHeader(bearerHeader(token)))
	if report.Code != http.StatusNoContent {
		t.Fatalf("relato: %d %s", report.Code, report.Body.String())
	}
	notice := "2 abas publicadas como unknown com a tela classificável"
	page := h.call(http.MethodGet, "/maquinas/"+id, nil, cookieHeader(cookie))
	if !strings.Contains(page.Body.String(), notice) || !strings.Contains(page.Body.String(), "herdr-recall doctor") {
		t.Fatal("aviso da mesa ausente no detalhe")
	}
	home := h.call(http.MethodGet, "/", nil, cookieHeader(cookie))
	if !strings.Contains(home.Body.String(), notice) {
		t.Fatal("aviso da mesa ausente na lista")
	}
	kept := []byte(`{"observed_at":"2026-11-13T00:10:00.000000000Z","pending_count":0,"conflict_count":0}`)
	if h.call(http.MethodPost, "/v1/diagnostics", kept, jsonHeader(bearerHeader(token))).Code != http.StatusNoContent {
		t.Fatal("relato sem contagem da mesa")
	}
	page = h.call(http.MethodGet, "/maquinas/"+id, nil, cookieHeader(cookie))
	if !strings.Contains(page.Body.String(), notice) || !strings.Contains(page.Body.String(), "0 itens pendentes") {
		t.Fatal("contagem da mesa foi apagada por um relato antigo do agente")
	}
	invalid := []byte(`{"observed_at":"2026-11-13T00:10:30.000000000Z","pending_count":0,"conflict_count":0,"desk_hidden":-1}`)
	mustCode(t, h.call(http.MethodPost, "/v1/diagnostics", invalid, jsonHeader(bearerHeader(token))), StatusUnprocessable, codeInvalidParams)
	page = h.call(http.MethodGet, "/maquinas/"+id, nil, cookieHeader(cookie))
	if !strings.Contains(page.Body.String(), notice) {
		t.Fatal("relato inválido apagou o aviso")
	}
	cleared := []byte(`{"observed_at":"2026-11-13T00:11:00.000000000Z","pending_count":0,"conflict_count":0,"desk_hidden":0}`)
	if h.call(http.MethodPost, "/v1/diagnostics", cleared, jsonHeader(bearerHeader(token))).Code != http.StatusNoContent {
		t.Fatal("relato que limpa a mesa")
	}
	page = h.call(http.MethodGet, "/maquinas/"+id, nil, cookieHeader(cookie))
	if strings.Contains(page.Body.String(), "com a tela classificável") {
		t.Fatal("aviso permaneceu depois da mesa voltar ao normal")
	}
}

func TestMigrationV3AddsDeskHidden(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v3.db")
	store := openAt(t, path)
	if err := store.CreateDevice("old", "Mesa", "hash-old", at(0)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`INSERT INTO agent_diagnostics
		(device_id, observed_at, received_at, pending_count, conflict_count, desk_hidden)
		VALUES ('old', '2026-11-13T00:00:00.000000000Z', '2026-11-13T00:00:00.000000000Z', 4, 1, 9)`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE agent_diagnostics DROP COLUMN desk_hidden`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = upgraded.Close() })
	var version, pending, conflicts, hidden int
	if err := upgraded.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 4 {
		t.Fatal(version)
	}
	err = upgraded.db.QueryRow(`SELECT pending_count, conflict_count, desk_hidden FROM agent_diagnostics WHERE device_id='old'`).Scan(&pending, &conflicts, &hidden)
	if err != nil || pending != 4 || conflicts != 1 || hidden != 0 {
		t.Fatalf("migração: %d %d %d %v", pending, conflicts, hidden, err)
	}
}
