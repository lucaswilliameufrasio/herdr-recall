package agent

import (
	"context"
	"strings"
	"testing"
)

func TestDeskChecksWarnsWhenPublishedStatusHidesTheScreen(t *testing.T) {
	calls := []string{}
	run := func(ctx context.Context, argv []string) ([]byte, error) {
		calls = append(calls, strings.Join(argv, " "))
		if len(argv) >= 3 && argv[2] == "list" {
			return []byte(`{"result":{"agents":[{"agent":"claude","agent_status":"unknown","pane_id":"w4:p36"},{"agent":"opencode","agent_status":"idle","pane_id":"w2:p1"}]}}`), nil
		}
		if len(argv) >= 3 && argv[2] == "explain" {
			return []byte(`{"result":{"state":"idle","screen_detection_skipped":false}}`), nil
		}
		t.Fatalf("comando inesperado: %v", argv)
		return nil, nil
	}
	checks := DeskChecks(context.Background(), run)
	if len(checks) != 1 || checks[0].Status != StatusWarn || checks[0].Name != "status" {
		t.Fatalf("check: %+v", checks)
	}
	if !strings.Contains(checks[0].Detail, "w4:p36 claude tela idle") {
		t.Fatalf("detalhe: %s", checks[0].Detail)
	}
	if len(calls) != 2 {
		t.Fatalf("chamadas: %v", calls)
	}
}

func TestDeskChecksAcceptsUnknownWhenTheScreenCannotClassify(t *testing.T) {
	run := func(ctx context.Context, argv []string) ([]byte, error) {
		if len(argv) >= 3 && argv[2] == "explain" {
			return []byte(`{"result":{"state":"unknown","screen_detection_skipped":false}}`), nil
		}
		return []byte(`{"result":{"agents":[{"agent":"claude","agent_status":"unknown","pane_id":"w4:p36"}]}}`), nil
	}
	checks := DeskChecks(context.Background(), run)
	if len(checks) != 1 || checks[0].Status != StatusOK {
		t.Fatalf("check: %+v", checks)
	}
}

func TestDeskChecksIgnoresScreenWhenDetectionIsSkipped(t *testing.T) {
	run := func(ctx context.Context, argv []string) ([]byte, error) {
		if len(argv) >= 3 && argv[2] == "explain" {
			return []byte(`{"state":"idle","screen_detection_skipped":true}`), nil
		}
		return []byte(`{"agents":[{"agent":"opencode","agent_status":"unknown","pane_id":"w2:p1"}]}`), nil
	}
	checks := DeskChecks(context.Background(), run)
	if len(checks) != 1 || checks[0].Status != StatusOK {
		t.Fatalf("check: %+v", checks)
	}
}

func TestDeskChecksFailsWhenHerdrDoesNotAnswer(t *testing.T) {
	run := func(ctx context.Context, argv []string) ([]byte, error) {
		return nil, context.DeadlineExceeded
	}
	checks := DeskChecks(context.Background(), run)
	if len(checks) != 1 || checks[0].Status != StatusFail || checks[0].Name != "herdr" {
		t.Fatalf("check: %+v", checks)
	}
}

func TestDeskHiddenCountsAFinishedCheck(t *testing.T) {
	run := func(ctx context.Context, argv []string) ([]byte, error) {
		if len(argv) >= 3 && argv[2] == "explain" {
			return []byte(`{"result":{"state":"idle","screen_detection_skipped":false}}`), nil
		}
		return []byte(`{"result":{"agents":[{"agent":"claude","agent_status":"unknown","pane_id":"w4:p36"},{"agent":"opencode","agent_status":"idle","pane_id":"w2:p1"}]}}`), nil
	}
	hidden, complete := DeskHidden(context.Background(), run)
	if !complete || hidden != 1 {
		t.Fatalf("mesa: %d %v", hidden, complete)
	}
}

func TestDeskHiddenStaysUnpublishedWhenHerdrDoesNotAnswer(t *testing.T) {
	run := func(ctx context.Context, argv []string) ([]byte, error) {
		return nil, context.DeadlineExceeded
	}
	hidden, complete := DeskHidden(context.Background(), run)
	if complete || hidden != 0 {
		t.Fatalf("mesa: %d %v", hidden, complete)
	}
}

func TestDeskHiddenStaysUnpublishedWhenAnyScreenCannotBeRead(t *testing.T) {
	run := func(ctx context.Context, argv []string) ([]byte, error) {
		if len(argv) >= 3 && argv[2] == "explain" {
			if len(argv) >= 5 && argv[4] == "w4:p36" {
				return []byte(`{"result":{"state":"idle","screen_detection_skipped":false}}`), nil
			}
			return nil, context.DeadlineExceeded
		}
		return []byte(`{"result":{"agents":[{"agent":"claude","agent_status":"unknown","pane_id":"w4:p36"},{"agent":"grok","agent_status":"unknown","pane_id":"w7:p18"}]}}`), nil
	}
	hidden, complete := DeskHidden(context.Background(), run)
	if complete || hidden != 0 {
		t.Fatalf("mesa: %d %v", hidden, complete)
	}
}
