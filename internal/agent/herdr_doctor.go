package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// RunHerdr runs one Herdr command with no shell. The caller chooses the argv.
func RunHerdr(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("comando vazio")
	}
	ctx, cancel := context.WithTimeout(ctx, herdrTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = nil
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return stdout.Bytes(), nil
}

// DeskChecks compares the status Herdr publishes with the status the screen
// classifies. A published unknown status hides idle, working, and blocked, so
// a finish notification does not fire. The check only reads Herdr.
func DeskChecks(ctx context.Context, run func(context.Context, []string) ([]byte, error)) []Check {
	scan := scanDesk(ctx, run)
	if scan.fail != nil {
		return []Check{*scan.fail}
	}
	if !scan.complete {
		return []Check{{
			Name:   "status",
			Status: StatusWarn,
			Detail: "a conferência parou antes de ver todas as abas",
		}}
	}
	if len(scan.stuck) > 0 {
		return []Check{{
			Name:   "status",
			Status: StatusWarn,
			Detail: stuckDetail(scan.stuck),
			Fix:    "solte a fonte que reportou unknown e grave a sessão com herdr pane report-agent-session, sem --state",
		}}
	}
	if scan.unread > 0 {
		return []Check{{
			Name:   "status",
			Status: StatusWarn,
			Detail: fmt.Sprintf("não foi possível ler a tela de %d abas publicadas como unknown", scan.unread),
		}}
	}
	return []Check{{
		Name:   "status",
		Status: StatusOK,
		Detail: "o status publicado acompanha a tela",
	}}
}

// DeskHidden counts panes whose published status hides a classifiable screen.
// complete is false when Herdr does not finish the check. A partial count is
// not returned, so the panel does not publish an exact number it did not finish.
func DeskHidden(ctx context.Context, run func(context.Context, []string) ([]byte, error)) (int, bool) {
	scan := scanDesk(ctx, run)
	if scan.fail != nil || !scan.complete || scan.unread > 0 {
		return 0, false
	}
	return len(scan.stuck), true
}

type deskScan struct {
	fail     *Check
	stuck    []deskFinding
	unread   int
	complete bool
}

func scanDesk(ctx context.Context, run func(context.Context, []string) ([]byte, error)) deskScan {
	raw, err := run(ctx, []string{"herdr", "agent", "list"})
	if err != nil {
		return deskScan{fail: &Check{
			Name:   "herdr",
			Status: StatusFail,
			Detail: "o Herdr não respondeu",
		}}
	}
	agents, err := parseDeskAgents(raw)
	if err != nil {
		return deskScan{fail: &Check{
			Name:   "herdr",
			Status: StatusFail,
			Detail: "a lista de agentes não veio em JSON",
		}}
	}
	scan := deskScan{complete: true, stuck: make([]deskFinding, 0)}
	for _, item := range agents {
		if ctx.Err() != nil {
			scan.complete = false
			return scan
		}
		if item.AgentStatus != "unknown" || strings.TrimSpace(item.Agent) == "" {
			continue
		}
		if !safePaneID(item.PaneID) {
			continue
		}
		explained, explainErr := run(ctx, []string{"herdr", "agent", "explain", "--json", item.PaneID})
		if explainErr != nil {
			scan.unread++
			continue
		}
		state, skipped, ok := parseExplain(explained)
		if !ok || skipped || !classifiableScreen(state) {
			continue
		}
		scan.stuck = append(scan.stuck, deskFinding{paneID: item.PaneID, agent: item.Agent, state: state})
	}
	return scan
}

type deskAgent struct {
	Agent       string `json:"agent"`
	AgentStatus string `json:"agent_status"`
	PaneID      string `json:"pane_id"`
}

type deskFinding struct {
	paneID string
	agent  string
	state  string
}

func parseDeskAgents(raw []byte) ([]deskAgent, error) {
	var wrapped struct {
		Result struct {
			Agents []deskAgent `json:"agents"`
		} `json:"result"`
		Agents []deskAgent `json:"agents"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	if wrapped.Result.Agents != nil {
		return wrapped.Result.Agents, nil
	}
	if wrapped.Agents != nil {
		return wrapped.Agents, nil
	}
	return nil, errors.New("lista ausente")
}

func parseExplain(raw []byte) (string, bool, bool) {
	var wrapped struct {
		Result struct {
			State   string `json:"state"`
			Skipped bool   `json:"screen_detection_skipped"`
		} `json:"result"`
		State   string `json:"state"`
		Skipped bool   `json:"screen_detection_skipped"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return "", false, false
	}
	if wrapped.Result.State != "" {
		return wrapped.Result.State, wrapped.Result.Skipped, true
	}
	if wrapped.State != "" {
		return wrapped.State, wrapped.Skipped, true
	}
	return "", false, false
}

func classifiableScreen(state string) bool {
	switch state {
	case "idle", "working", "blocked", "done":
		return true
	default:
		return false
	}
}

func safePaneID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, char := range id {
		if char >= 'a' && char <= 'z' {
			continue
		}
		if char >= 'A' && char <= 'Z' {
			continue
		}
		if char >= '0' && char <= '9' {
			continue
		}
		if char == ':' {
			continue
		}
		return false
	}
	return true
}

func stuckDetail(stuck []deskFinding) string {
	limit := len(stuck)
	if limit > 8 {
		limit = 8
	}
	parts := make([]string, 0, limit)
	for _, item := range stuck[:limit] {
		parts = append(parts, item.paneID+" "+item.agent+" tela "+item.state)
	}
	text := fmt.Sprintf("%d abas publicadas como unknown com a tela classificável: %s", len(stuck), strings.Join(parts, ", "))
	if len(stuck) > 8 {
		text = text + fmt.Sprintf(" e mais %d", len(stuck)-8)
	}
	return text
}
