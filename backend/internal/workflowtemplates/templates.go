// Package workflowtemplates is the built-in catalog of ready-made workflow
// graphs. The catalog data lives in templates.json (ported from the
// frontend's original example definitions); nothing is stored until a user
// instantiates a template, always inactive so it can be reviewed first.
package workflowtemplates

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/abubakarsiddik31/golem-chatbot/internal/workflow"
)

// Template is one catalog entry: a complete workflow graph plus the
// metadata the gallery shows for it. Icon is a lucide component name the
// frontend maps to its icon set.
type Template struct {
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	Category        string          `json:"category"`
	Tagline         string          `json:"tagline"`
	Description     string          `json:"description"`
	Icon            string          `json:"icon"`
	Badge           string          `json:"badge"`
	TriggerType     string          `json:"triggerType"`
	ExposeAsTool    bool            `json:"exposeAsTool"`
	ToolName        string          `json:"toolName,omitempty"`
	ToolDescription string          `json:"toolDescription,omitempty"`
	Nodes           []workflow.Node `json:"nodes"`
	Edges           []workflow.Edge `json:"edges"`
}

//go:embed templates.json
var catalogJSON []byte

var (
	catalogOnce sync.Once
	catalog     []Template
	catalogErr  error
)

func load() ([]Template, error) {
	catalogOnce.Do(func() {
		catalogErr = json.Unmarshal(catalogJSON, &catalog)
		if catalogErr != nil {
			catalogErr = fmt.Errorf("workflow templates catalog: %w", catalogErr)
		}
	})
	return catalog, catalogErr
}

// All returns a copy of the full catalog.
func All() []Template {
	all, err := load()
	if err != nil {
		return nil
	}
	out := make([]Template, len(all))
	for i, t := range all {
		out[i] = clone(t)
	}
	return out
}

// Get returns one template by id.
func Get(id string) (Template, bool) {
	all, err := load()
	if err != nil {
		return Template{}, false
	}
	for _, t := range all {
		if t.ID == id {
			return clone(t), true
		}
	}
	return Template{}, false
}

func clone(t Template) Template {
	out := t
	out.Nodes = make([]workflow.Node, len(t.Nodes))
	for i, n := range t.Nodes {
		out.Nodes[i] = n
		if n.Data != nil {
			data := make(map[string]any, len(n.Data))
			for k, v := range n.Data {
				data[k] = v
			}
			out.Nodes[i].Data = data
		}
	}
	out.Edges = make([]workflow.Edge, len(t.Edges))
	copy(out.Edges, t.Edges)
	return out
}
