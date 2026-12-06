package workflowtemplates

import (
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
)

func TestCatalogIsValid(t *testing.T) {
	all := All()
	if len(all) < 6 {
		t.Fatalf("want at least 6 templates, got %d", len(all))
	}
	seen := map[string]bool{}
	for _, tpl := range all {
		if tpl.ID == "" || seen[tpl.ID] {
			t.Fatalf("empty or duplicate id %q", tpl.ID)
		}
		seen[tpl.ID] = true
		if tpl.Title == "" || tpl.Description == "" || tpl.Icon == "" {
			t.Errorf("%s: missing title, description or icon", tpl.ID)
		}
		if len(tpl.Nodes) == 0 {
			t.Errorf("%s: no nodes", tpl.ID)
			continue
		}
		nodeIDs := map[string]bool{}
		for _, n := range tpl.Nodes {
			if n.ID == "" || nodeIDs[n.ID] {
				t.Errorf("%s: empty or duplicate node id %q", tpl.ID, n.ID)
			}
			nodeIDs[n.ID] = true
			if _, ok := workflow.DefaultExecutors[n.Type]; !ok {
				t.Errorf("%s: node %q has unknown type %q", tpl.ID, n.ID, n.Type)
			}
		}
		for _, e := range tpl.Edges {
			if !nodeIDs[e.Source] || !nodeIDs[e.Target] {
				t.Errorf("%s: edge %q from %q to %q references a missing node", tpl.ID, e.ID, e.Source, e.Target)
			}
		}
		if tpl.ExposeAsTool && tpl.ToolName == "" {
			t.Errorf("%s: exposed as a tool but has no tool name", tpl.ID)
		}
	}
}

func TestGetAndAllCopy(t *testing.T) {
	if _, ok := Get("nope"); ok {
		t.Fatal("unknown id must miss")
	}
	tpl, ok := Get("weather-agent-tool")
	if !ok || !tpl.ExposeAsTool || tpl.ToolName != "get_city_weather" {
		t.Fatalf("get: %+v %v", tpl, ok)
	}
	a := All()
	first := a[0].ID
	a[0].Nodes[0].ID = "mutated"
	a[0].ID = "mutated"
	again, _ := Get(first)
	if again.Nodes[0].ID == "mutated" || again.ID == "mutated" {
		t.Fatal("All/Get must return copies")
	}
}
