package reqid

import (
	"context"
	"strings"
	"testing"
)

func TestSanitize(t *testing.T) {
	cases := []struct {
		name, in string
		keep     bool
	}{
		{"valid", "abc12345", true},
		{"valid dotted", "req.id_01-xyz", true},
		{"too short", "abc", false},
		{"too long", strings.Repeat("a", 65), false},
		{"newline", "abcdefgh\nINJECT", false},
		{"space", "abc defgh", false},
		{"empty", "", false},
		{"unicode", "abcdefghé", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Sanitize(c.in)
			if c.keep && got != c.in {
				t.Fatalf("Sanitize(%q) = %q, want unchanged", c.in, got)
			}
			if !c.keep && (got == c.in || !valid.MatchString(got)) {
				t.Fatalf("Sanitize(%q) = %q, want a fresh valid id", c.in, got)
			}
		})
	}
}

func TestContextRoundTrip(t *testing.T) {
	if got := From(context.Background()); got != "" {
		t.Fatalf("From(empty) = %q", got)
	}
	ctx := With(context.Background(), "abc12345")
	if got := From(ctx); got != "abc12345" {
		t.Fatalf("From = %q", got)
	}
}
