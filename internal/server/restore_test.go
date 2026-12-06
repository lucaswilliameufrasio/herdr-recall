package server

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"herdr-recall/internal/agent"
	"herdr-recall/internal/contract"
)

func TestRestoreRequestIsAppliedByTheAgent(t *testing.T) {
	var access bytes.Buffer
	h := newHarness(t, Options{Loopback: true, AccessLog: &access})
	h.setupOperator(t)
	cookie, csrf := h.login(t)
	code, _ := h.issueCode(t, cookie, csrf)
	deviceID, token, _ := h.enroll(t, code, "Mesa")
	code2, _ := h.issueCode(t, cookie, csrf)
	_, otherToken, _ := h.enroll(t, code2, "Outra")
	const secretDir = "/tmp/segredo-restore-unico"
	const session = "mesa-secreta"
	body, err := contract.MarshalSnapshot(contract.Snapshot{
		SnapshotID: "0123456789abcdef",
		Host:       "desk",
		BootID:     "boot-1",
		CapturedAt: "2026-11-13T00:10:00.000000000Z",
		Panes: []contract.Pane{{
			WorkspaceID: "w1", WorkspaceLabel: "mesa", TabID: "t1", TabLabel: "aba",
			PaneID: "p0", PaneLabel: "pane", Cwd: secretDir,
			MatchBasis: contract.MatchNone, Confidence: contract.ConfidenceLow,
		}},
		Layouts: []contract.Layout{{
			WorkspaceID: "w1", TabID: "t1", WorkspaceNumber: 1, TabNumber: 1,
			Root: &contract.Node{Type: contract.NodePane, PaneID: "p0"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ingested := h.call(http.MethodPost, "/v1/snapshots", body, jsonHeader(bearerHeader(token)))
	if ingested.Code != http.StatusOK && ingested.Code != statusCreated {
		t.Fatalf("captura %d %s", ingested.Code, ingested.Body.String())
	}
	denied := h.call(http.MethodPost, "/maquinas/"+deviceID+"/restaurar", []byte(`{"session":"`+session+`","boot":"boot-1"}`), cookieHeader(cookie))
	mustCode(t, denied, statusForbidden, codeForbidden)
	bad := h.call(http.MethodPost, "/maquinas/"+deviceID+"/restaurar", []byte(`{"session":"default","boot":"boot-1"}`), h.operatorHeader(cookie, csrf))
	mustCode(t, bad, StatusUnprocessable, codeInvalidParams)
	created := h.call(http.MethodPost, "/maquinas/"+deviceID+"/restaurar", []byte(`{"session":"`+session+`","boot":"boot-1"}`), h.operatorHeader(cookie, csrf))
	if created.Code != statusCreated || strings.Contains(created.Body.String(), secretDir) || strings.Contains(created.Body.String(), "herdr") {
		t.Fatalf("pedido %d %s", created.Code, created.Body.String())
	}
	live := httptest.NewServer(h.server.Handler())
	t.Cleanup(live.Close)
	otherActed, err := agent.ApplyRemoteRestores(context.Background(), live.URL, otherToken, nil, func(context.Context, []string) ([]byte, error) {
		t.Fatal("outro agente executou")
		return nil, nil
	})
	if err != nil || otherActed != 0 {
		t.Fatalf("outro agente: %v %d", err, otherActed)
	}
	var calls [][]string
	acted, err := agent.ApplyRemoteRestores(context.Background(), live.URL, token, nil, func(_ context.Context, argv []string) ([]byte, error) {
		calls = append(calls, append([]string{}, argv...))
		if len(argv) == 0 || argv[0] != "herdr" {
			t.Fatalf("argv %v", argv)
		}
		joined := strings.Join(argv, "\x00")
		if strings.Contains(joined, "api\x00snapshot") {
			return []byte(`{"result":{"snapshot":{"workspaces":[]}}}`), nil
		}
		if strings.Contains(joined, "workspace\x00create") {
			return []byte(`{"result":{"workspace":{"workspace_id":"nw"},"tab":{"tab_id":"nt"},"root_pane":{"pane_id":"np"}}}`), nil
		}
		return []byte(`{"result":{"tab":{"tab_id":"nt"},"pane":{"pane_id":"np"},"root_pane":{"pane_id":"np"}}}`), nil
	})
	if err != nil || acted != 1 || len(calls) == 0 {
		t.Fatalf("agente: %v acted=%d calls=%d", err, acted, len(calls))
	}
	var status string
	if err := h.store.db.QueryRow(`SELECT status FROM restore_requests WHERE device_id=?`, deviceID).Scan(&status); err != nil || status != "done" {
		t.Fatalf("estado %s %v", status, err)
	}
	page := h.call(http.MethodGet, "/maquinas/"+deviceID, nil, cookieHeader(cookie))
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "concluída pelo agente") || !strings.Contains(page.Body.String(), "Pedir restauração") || !strings.Contains(page.Body.String(), "Sem sessão para restaurar.") {
		t.Fatal("painel")
	}
	if strings.Contains(access.String(), secretDir) || strings.Contains(access.String(), session) || strings.Contains(access.String(), token) {
		t.Fatal("log revelou dados")
	}
	again, err := agent.ApplyRemoteRestores(context.Background(), live.URL, token, nil, func(context.Context, []string) ([]byte, error) {
		t.Fatal("pediu de novo")
		return nil, nil
	})
	if err != nil || again != 0 {
		t.Fatalf("repetição %v %d", err, again)
	}
}

func TestMigrationV2AddsRestoreRequests(t *testing.T) {
	path := t.TempDir() + "/v2.db"
	store := openAt(t, path)
	if err := store.CreateDevice("old", "Mesa", "hash-old", at(0)); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE restore_requests`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE agent_diagnostics DROP COLUMN desk_hidden`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 2`); err != nil {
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
	var version int
	if err := upgraded.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version != 4 {
		t.Fatal(version)
	}
	if count(t, upgraded, `SELECT COUNT(*) FROM devices WHERE id='old'`) != 1 {
		t.Fatal("migração perdeu máquina")
	}
	var name string
	if err := upgraded.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='restore_requests'`).Scan(&name); err != nil {
		t.Fatal(err)
	}
}
