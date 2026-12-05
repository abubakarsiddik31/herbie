package chat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/abubakarsiddik31/golem/model"
)

const (
	maxCaptureFacts = 3
	maxCaptureRunes = 300
)

const memoryExtractPrompt = "You extract durable facts about the USER from one chat exchange, to remember across future conversations. " +
	"Only include enduring personal facts, preferences or standing instructions the user stated about themselves. " +
	"Skip anything about the task at hand, one-off requests, and facts already listed under KNOWN. " +
	"Reply with a JSON array of at most 3 short strings, or [] if there is nothing worth remembering. JSON only.\n\n"

// MemoryExtractor proposes long-term memories from a finished exchange. The
// model is resolved from the registry per call, like TitleGenerator.
type MemoryExtractor struct {
	registry  *ModelRegistry
	modelName string
}

func NewMemoryExtractor(registry *ModelRegistry, modelName string) *MemoryExtractor {
	return &MemoryExtractor{registry: registry, modelName: modelName}
}

// ModelName reports the configured model for usage metering.
func (e *MemoryExtractor) ModelName() string {
	if e == nil {
		return ""
	}
	return e.modelName
}

// Extract returns candidate facts for the exchange; known are existing
// memories the model should not repeat.
func (e *MemoryExtractor) Extract(ctx context.Context, user, assistant string, known []string) ([]string, model.Usage, error) {
	if e == nil || e.registry == nil || e.modelName == "" {
		return nil, model.Usage{}, errors.New("memory capture model is not configured")
	}
	client, err := e.registry.Resolve(RunSpec{Model: e.modelName})
	if err != nil {
		return nil, model.Usage{}, err
	}
	var sb strings.Builder
	sb.WriteString(memoryExtractPrompt)
	sb.WriteString("KNOWN:\n")
	for _, k := range known {
		sb.WriteString("- " + k + "\n")
	}
	sb.WriteString("\nUSER: " + user + "\n\nASSISTANT: " + assistant + "\n")
	resp, err := client.Generate(ctx, model.Request{
		Messages: []model.Message{{Role: model.RoleUser, Content: sb.String()}},
	})
	if err != nil {
		return nil, model.Usage{}, err
	}
	return ParseCapturedFacts(resp.Message.Content), resp.Usage, nil
}

// ParseCapturedFacts tolerantly decodes the model's JSON array (code fences
// allowed), trimming, dropping empties and over-long entries, capped at 3.
func ParseCapturedFacts(raw string) []string {
	raw = strings.TrimSpace(raw)
	if i, j := strings.Index(raw, "["), strings.LastIndex(raw, "]"); i >= 0 && j > i {
		raw = raw[i : j+1]
	}
	var facts []string
	if json.Unmarshal([]byte(raw), &facts) != nil {
		return nil
	}
	var out []string
	for _, f := range facts {
		f = strings.TrimSpace(f)
		if f == "" || len([]rune(f)) > maxCaptureRunes {
			continue
		}
		out = append(out, f)
		if len(out) == maxCaptureFacts {
			break
		}
	}
	return out
}
