package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"herdr-recall/internal/contract"
)

func TestAccessLogOmitsSecrets(t *testing.T) {
	const (
		secretCwd     = "/home/segredo/projeto-unico-recall"
		secretSession = "ses_segredo_unico_recall"
		secretQuery   = "senha-na-query-recall"
		secretHeader  = "token-no-header-recall"
	)
	var log bytes.Buffer
	h := newHarness(t, Options{Loopback: true, AccessLog: &log, SetupToken: secretHeader})
	h.call(http.MethodGet, "/healthz?cwd="+secretCwd+"&password="+secretQuery, nil, nil)
	h.call(http.MethodGet, "/"+secretCwd, nil, nil)
	setup := []byte(`{"password":"` + testPassword + `"}`)
	header := jsonHeader(nil)
	header.Set("X-Setup-Token", secretHeader)
	mustJSON(t, h.call(http.MethodPost, "/acesso/setup", setup, header), statusCreated, nil)
	cookie, csrf := h.login(t)
	code, _ := h.issueCode(t, cookie, csrf)
	deviceID, token, _ := h.enroll(t, code, "Mesa")
	raw, err := contract.MarshalSnapshot(contract.Snapshot{
		SnapshotID: "0123456789abcdef",
		Host:       "desk",
		BootID:     "boot-segredo",
		CapturedAt: stampAt(10),
		Panes: []contract.Pane{{
			WorkspaceID:  "w1",
			TabID:        "t1",
			PaneID:       "p1",
			Cwd:          secretCwd,
			HerdrSession: secretSession,
			Harness:      contract.HarnessOpenCode,
			SessionID:    secretSession,
			ResumeArgv:   []string{contract.HarnessOpenCode, "--session", secretSession},
			MatchBasis:   contract.MatchHerdrAgentSession,
			Confidence:   contract.ConfidenceHigh,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	auth := jsonHeader(bearerHeader(token))
	rec := h.call(http.MethodPost, "/v1/snapshots", raw, auth)
	if rec.Code != http.StatusOK {
		t.Fatalf("snapshot: %d %s", rec.Code, rec.Body.String())
	}
	h.call(http.MethodGet, "/maquinas/"+deviceID+"?boot="+secretSession, nil, cookieHeader(cookie))

	allowed := map[string]bool{
		"ts": true, "level": true, "msg": true, "device_id": true,
		"snapshot_id": true, "status": true, "bytes": true, "boot_id": true,
	}
	var sawHealth bool
	var sawSnapshot bool
	for _, line := range strings.Split(strings.TrimSpace(log.String()), "\n") {
		for _, secret := range []string{testPassword, secretCwd, secretSession, secretQuery, secretHeader, token, cookie, csrf} {
			if strings.Contains(line, secret) {
				t.Fatalf("segredo no log: %s", line)
			}
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(line), &fields); err != nil {
			t.Fatalf("linha: %v %s", err, line)
		}
		for key := range fields {
			if !allowed[key] {
				t.Fatalf("campo %s", key)
			}
		}
		if fields["msg"] == "GET /healthz" && fields["status"] == float64(200) {
			sawHealth = true
			if _, ok := fields["device_id"]; ok {
				t.Fatal("healthz ganhou device_id")
			}
		}
		if fields["msg"] == "POST /v1/snapshots" {
			sawSnapshot = true
			if fields["device_id"] != deviceID || fields["snapshot_id"] != "0123456789abcdef" || fields["boot_id"] != "boot-segredo" {
				t.Fatalf("ids: %s", line)
			}
		}
		if strings.Contains(line, "unmatched") && strings.Contains(line, secretCwd) {
			t.Fatal("caminho desconhecido entrou no log")
		}
	}
	if !sawHealth || !sawSnapshot {
		t.Fatalf("linhas faltando health=%v snapshot=%v\n%s", sawHealth, sawSnapshot, log.String())
	}
}
