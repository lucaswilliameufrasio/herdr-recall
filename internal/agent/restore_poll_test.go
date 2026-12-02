package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"herdr-recall/internal/contract"
)

func TestApplyRemoteRestoresUsesTheInjectedRunner(t *testing.T) {
	var calls [][]string
	var reported string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Fatal("token")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/restores":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"requests":[{"id":"0123456789abcdef0123456789abcdef","session":"limpa","desk":` + restoreDeskJSON(t) + `}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/restores/0123456789abcdef0123456789abcdef":
			reported = r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("rota %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	acted, err := ApplyRemoteRestores(context.Background(), server.URL, "synthetic-token", nil, func(_ context.Context, argv []string) ([]byte, error) {
		calls = append(calls, append([]string{}, argv...))
		if len(argv) == 0 || argv[0] != "herdr" {
			t.Fatalf("argv %v", argv)
		}
		joined := strings.Join(argv, "\x00")
		switch {
		case strings.Contains(joined, "api\x00snapshot"):
			return []byte(`{"result":{"snapshot":{"workspaces":[]}}}`), nil
		case strings.Contains(joined, "workspace\x00create"):
			return []byte(`{"result":{"workspace":{"workspace_id":"nw","number":1},"tab":{"tab_id":"nt"},"root_pane":{"pane_id":"np"}}}`), nil
		case strings.Contains(joined, "tab\x00rename"):
			return []byte(`{"result":{"tab":{"tab_id":"nt"}}}`), nil
		case strings.Contains(joined, "pane\x00split"):
			return []byte(`{"result":{"pane":{"pane_id":"sp"}}}`), nil
		case strings.Contains(joined, "tab\x00create"):
			return []byte(`{"result":{"tab":{"tab_id":"nt2"},"root_pane":{"pane_id":"tp"}}}`), nil
		case strings.Contains(joined, "pane\x00zoom"):
			return []byte(`{"result":{"pane":{"pane_id":"tp"}}}`), nil
		case strings.Contains(joined, "agent\x00start"):
			return []byte(`{"result":{"agent":"opencode1"}}`), nil
		default:
			return []byte(`{"result":{"pane":{"pane_id":"np"}}}`), nil
		}
	})
	if err != nil || acted != 1 || reported == "" || len(calls) == 0 {
		t.Fatalf("acted %d err %v calls %d", acted, err, len(calls))
	}
	if strings.Contains(strings.Join(calls[0], " "), "sh ") {
		t.Fatal("shell")
	}
}

func TestHerdrCommandRejectsAShell(t *testing.T) {
	if herdrCommandAllowed([]string{"sh", "-c", "echo segredo"}) {
		t.Fatal("shell aceito")
	}
	if herdrCommandAllowed([]string{"herdr"}) {
		t.Fatal("comando curto")
	}
	if !herdrCommandAllowed([]string{"herdr", "api", "snapshot"}) {
		t.Fatal("herdr recusado")
	}
}

func restoreDeskJSON(t *testing.T) string {
	t.Helper()
	raw, err := contract.MarshalSnapshot(restoreDesk())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
