package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem/model"
	"github.com/abubakarsiddik31/golem/tool"
)

func TestDeepResearchToolStartsRunAndReturnsImmediately(t *testing.T) {
	var asked string
	deps := Deps{StartResearch: func(_ context.Context, q string) (string, error) {
		asked = q
		return "run-7", nil
	}}
	res, err := DeepResearchTool(false).Exec(context.Background(), deps, json.RawMessage(`{"question":"  Why is the sky blue? "}`))
	if err != nil {
		t.Fatal(err)
	}
	if asked != "Why is the sky blue?" {
		t.Fatalf("question not trimmed: %q", asked)
	}
	if !strings.Contains(res.Text, "run-7") || !strings.Contains(res.Text, "/research/run-7") {
		t.Fatalf("result must name the run and its progress view: %q", res.Text)
	}
}

func TestDeepResearchToolDefersForApproval(t *testing.T) {
	called := false
	deps := Deps{StartResearch: func(context.Context, string) (string, error) { called = true; return "x", nil }}
	_, err := DeepResearchTool(true).Exec(context.Background(), deps, json.RawMessage(`{"question":"q"}`))
	var d *tool.Deferred
	if !errors.As(err, &d) || d.Kind != tool.DeferApproval || !strings.Contains(d.Reason, "q") {
		t.Fatalf("want approval deferral, got %v", err)
	}
	if called {
		t.Fatal("an unapproved call must not start a run")
	}
}

func TestDeepResearchToolRejectsEmptyQuestion(t *testing.T) {
	_, err := DeepResearchTool(false).Exec(context.Background(), Deps{}, json.RawMessage(`{"question":"  "}`))
	var retry *model.ModelRetry
	if !errors.As(err, &retry) {
		t.Fatalf("want ModelRetry, got %v", err)
	}
}

func TestDeepResearchToolSurfacesStartFailureAndUnavailable(t *testing.T) {
	deps := Deps{StartResearch: func(context.Context, string) (string, error) { return "", errors.New("usage budget reached") }}
	res, err := DeepResearchTool(false).Exec(context.Background(), deps, json.RawMessage(`{"question":"q"}`))
	if err != nil || !strings.Contains(res.Text, "usage budget reached") {
		t.Fatalf("start failure must be model-visible: %v %q", err, res.Text)
	}
	res, err = DeepResearchTool(false).Exec(context.Background(), Deps{}, json.RawMessage(`{"question":"q"}`))
	if err != nil || !strings.Contains(res.Text, "unavailable") {
		t.Fatalf("nil seam: %v %q", err, res.Text)
	}
}

func TestResearchStatusTool(t *testing.T) {
	deps := Deps{ResearchStatus: func(_ context.Context, id string) (string, error) { return "status of " + id, nil }}
	res, err := ResearchStatusTool().Exec(context.Background(), deps, json.RawMessage(`{"run_id":" abc "}`))
	if err != nil || res.Text != "status of abc" {
		t.Fatalf("%v %q", err, res.Text)
	}
	if _, err := ResearchStatusTool().Exec(context.Background(), deps, json.RawMessage(`{}`)); err == nil {
		t.Fatal("missing run_id must be a correctable error")
	}
	deps.ResearchStatus = func(context.Context, string) (string, error) { return "", errors.New("not found") }
	res, _ = ResearchStatusTool().Exec(context.Background(), deps, json.RawMessage(`{"run_id":"x"}`))
	if !strings.Contains(res.Text, "not found") {
		t.Fatalf("lookup error must be model-visible: %q", res.Text)
	}
}

func TestResearchToolsStayAdvertisedUnderToolSearch(t *testing.T) {
	tools := []tool.Tool[Deps]{DeepResearchTool(false), ResearchStatusTool(), {Name: "a"}, {Name: "b"}, {Name: "c"}}
	active, deferred := splitTools(tools, 2)
	if len(active) != 2 || len(deferred) != 3 {
		t.Fatalf("research tools are core: active=%d deferred=%d", len(active), len(deferred))
	}
}
