package bottemplates

import (
	"testing"
	"unicode/utf8"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func TestCatalogIsValid(t *testing.T) {
	all := All()
	if len(all) < 6 {
		t.Fatalf("want at least 6 templates, got %d", len(all))
	}
	colors := map[string]bool{"sage": true, "sky": true, "amber": true, "rose": true, "violet": true, "slate": true}
	seen := map[string]bool{}
	for _, tpl := range all {
		if tpl.ID == "" || seen[tpl.ID] {
			t.Fatalf("empty or duplicate id %q", tpl.ID)
		}
		seen[tpl.ID] = true
		if n := utf8.RuneCountInString(tpl.Name); n < 1 || n > 64 {
			t.Errorf("%s: name length %d", tpl.ID, n)
		}
		if n := utf8.RuneCountInString(tpl.Instructions); n < 1 || n > 8000 {
			t.Errorf("%s: instructions length %d", tpl.ID, n)
		}
		if !colors[tpl.Color] || utf8.RuneCountInString(tpl.Emoji) > 8 {
			t.Errorf("%s: bad color/emoji", tpl.ID)
		}
		if tpl.Description == "" || tpl.Sample == "" || len(tpl.Tools) == 0 {
			t.Errorf("%s: missing description, sample or tools", tpl.ID)
		}
		if _, err := parser.Parse(tpl.Routine.Schedule); err != nil {
			t.Errorf("%s: schedule %q: %v", tpl.ID, tpl.Routine.Schedule, err)
		}
		if tpl.Routine.Name == "" || tpl.Routine.Prompt == "" {
			t.Errorf("%s: routine needs a name and prompt", tpl.ID)
		}
		if tpl.Budget.DailyUSD < 0 || tpl.Budget.MonthlyUSD < tpl.Budget.DailyUSD {
			t.Errorf("%s: odd budget %+v", tpl.ID, tpl.Budget)
		}
	}
}

func TestGetAndAllCopy(t *testing.T) {
	if _, ok := Get("nope"); ok {
		t.Fatal("unknown id must miss")
	}
	tpl, ok := Get("inbox-triage")
	if !ok || tpl.Name != "Inbox triage" {
		t.Fatalf("get: %+v %v", tpl, ok)
	}
	a := All()
	a[0].Name = "mutated"
	if All()[0].Name == "mutated" {
		t.Fatal("All must return a copy")
	}
}
