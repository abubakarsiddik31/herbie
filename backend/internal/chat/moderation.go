package chat

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/abubakarsiddik31/golem/guard"
)

// Moderation stages passed to a Moderation check.
const (
	ModerationInput  = "input"
	ModerationOutput = "output"
)

// Moderation is the configurable content hook behind golem's guard seam. It
// screens the user prompt before the first model call and the final assistant
// text before it is decoded. A nil Moderation (the default) installs no
// guards at all, so runs are unchanged unless an operator opts in.
//
// Check returns a non-empty reason to block the text; guards are guardrails
// against accidents, not a security boundary.
type Moderation struct {
	Check func(ctx context.Context, stage, text string) string
}

// NewPatternModeration builds a Moderation that blocks text matching any of
// the case-insensitive regular expressions. An empty list returns nil
// (moderation off); an invalid pattern is an error so misconfiguration fails
// at boot instead of silently letting content through.
func NewPatternModeration(patterns []string) (*Moderation, error) {
	var res []*regexp.Regexp
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		re, err := regexp.Compile("(?i)" + p)
		if err != nil {
			return nil, fmt.Errorf("moderation pattern %q: %w", p, err)
		}
		res = append(res, re)
	}
	if len(res) == 0 {
		return nil, nil
	}
	return &Moderation{Check: func(_ context.Context, _, text string) string {
		for _, re := range res {
			if re.MatchString(text) {
				return "content blocked by moderation policy"
			}
		}
		return ""
	}}, nil
}

func (m *Moderation) inputGuard() guard.InputGuard {
	return func(ctx context.Context, prompt string) guard.Result {
		if reason := m.Check(ctx, ModerationInput, prompt); reason != "" {
			return guard.Block(reason)
		}
		return guard.Allow()
	}
}

func (m *Moderation) outputGuard() guard.OutputGuard {
	return func(ctx context.Context, content string) guard.Result {
		if reason := m.Check(ctx, ModerationOutput, content); reason != "" {
			return guard.Block(reason)
		}
		return guard.Allow()
	}
}
