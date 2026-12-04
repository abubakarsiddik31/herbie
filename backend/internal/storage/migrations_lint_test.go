package storage

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	gooseUpRe   = regexp.MustCompile(`(?i)^--\s*\+goose\s+up\b`)
	gooseDownRe = regexp.MustCompile(`(?i)^--\s*\+goose\s+down\b`)
)

// lintMigration returns the problems found in one goose migration file.
func lintMigration(name, content string) []string {
	var problems []string
	upLine, downLine := -1, -1
	var down []string
	for i, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case gooseUpRe.MatchString(trimmed):
			if upLine >= 0 {
				problems = append(problems, fmt.Sprintf("%s: more than one '-- +goose Up'", name))
			} else {
				upLine = i
			}
		case gooseDownRe.MatchString(trimmed):
			if downLine >= 0 {
				problems = append(problems, fmt.Sprintf("%s: more than one '-- +goose Down'", name))
			} else {
				downLine = i
			}
		case downLine >= 0 && trimmed != "" && !strings.HasPrefix(trimmed, "--"):
			down = append(down, trimmed)
		}
	}
	switch {
	case upLine < 0:
		problems = append(problems, fmt.Sprintf("%s: missing '-- +goose Up'", name))
	case downLine < 0:
		problems = append(problems, fmt.Sprintf("%s: missing '-- +goose Down'", name))
	case downLine < upLine:
		problems = append(problems, fmt.Sprintf("%s: '-- +goose Down' precedes '-- +goose Up'", name))
	case len(down) == 0:
		problems = append(problems, fmt.Sprintf("%s: Down section has no SQL statement (only comments or blank lines)", name))
	}
	return problems
}

// lintAtlasSum checks that atlas.sum lists exactly the given migration files.
func lintAtlasSum(sum string, files []string) []string {
	listed := map[string]bool{}
	for i, line := range strings.Split(sum, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || (i == 0 && strings.HasPrefix(line, "h1:")) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !strings.HasPrefix(fields[1], "h1:") {
			return []string{fmt.Sprintf("atlas.sum line %d is malformed: %q", i+1, line)}
		}
		listed[fields[0]] = true
	}
	var problems []string
	for _, f := range files {
		if !listed[f] {
			problems = append(problems, fmt.Sprintf("atlas.sum does not list %s (run atlas migrate hash)", f))
		}
		delete(listed, f)
	}
	var stale []string
	for f := range listed {
		stale = append(stale, f)
	}
	sort.Strings(stale)
	for _, f := range stale {
		problems = append(problems, fmt.Sprintf("atlas.sum lists %s which is not a migration file", f))
	}
	return problems
}

func lintMigrationFS(fsys fs.FS, dir, atlasSum string) ([]string, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, err
	}
	var problems, files []string
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".sql" {
			continue
		}
		b, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		files = append(files, e.Name())
		problems = append(problems, lintMigration(e.Name(), string(b))...)
	}
	if len(files) == 0 {
		problems = append(problems, "no migration files found")
	}
	return append(problems, lintAtlasSum(atlasSum, files)...), nil
}

func TestMigrationsLint(t *testing.T) {
	sum, err := os.ReadFile("migrations/atlas.sum")
	if err != nil {
		t.Fatalf("read atlas.sum: %v", err)
	}
	problems, err := lintMigrationFS(migrationsFS, "migrations", string(sum))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestLintMigrationAcceptsWellFormed(t *testing.T) {
	good := "-- +goose Up\nCREATE TABLE t (id int);\n\n-- +goose Down\n-- destructive: drops data\nDROP TABLE t;\n"
	if p := lintMigration("ok.sql", good); len(p) != 0 {
		t.Fatalf("unexpected problems: %v", p)
	}
	withBlocks := "-- +goose Up\n-- +goose StatementBegin\nSELECT 1;\n-- +goose StatementEnd\n-- +goose Down\n-- +goose StatementBegin\nSELECT 2;\n-- +goose StatementEnd\n"
	if p := lintMigration("blocks.sql", withBlocks); len(p) != 0 {
		t.Fatalf("statement blocks flagged: %v", p)
	}
}

func TestLintMigrationRejectsBadInputs(t *testing.T) {
	cases := map[string]struct {
		content string
		want    string
	}{
		"no markers":       {"CREATE TABLE t (id int);\n", "missing '-- +goose Up'"},
		"no down":          {"-- +goose Up\nCREATE TABLE t (id int);\n", "missing '-- +goose Down'"},
		"down before up":   {"-- +goose Down\nDROP TABLE t;\n-- +goose Up\nCREATE TABLE t (id int);\n", "precedes"},
		"empty down":       {"-- +goose Up\nCREATE TABLE t (id int);\n-- +goose Down\n", "no SQL statement"},
		"comment only":     {"-- +goose Up\nCREATE TABLE t (id int);\n-- +goose Down\n-- TODO write this\n\n", "no SQL statement"},
		"markers only":     {"-- +goose Up\nSELECT 1;\n-- +goose Down\n-- +goose StatementBegin\n-- +goose StatementEnd\n", "no SQL statement"},
		"duplicate up":     {"-- +goose Up\nSELECT 1;\n-- +goose Up\n-- +goose Down\nSELECT 2;\n", "more than one '-- +goose Up'"},
		"duplicate down":   {"-- +goose Up\nSELECT 1;\n-- +goose Down\nSELECT 2;\n-- +goose Down\n", "more than one '-- +goose Down'"},
		"down only in sql": {"-- +goose Up\nSELECT '-- +goose Down';\n", "missing '-- +goose Down'"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			p := lintMigration("bad.sql", tc.content)
			if len(p) == 0 {
				t.Fatal("expected a problem")
			}
			if !strings.Contains(strings.Join(p, "\n"), tc.want) {
				t.Fatalf("problems %v do not mention %q", p, tc.want)
			}
		})
	}
}

func TestLintAtlasSum(t *testing.T) {
	sum := "h1:abc=\na.sql h1:111=\nb.sql h1:222=\n"
	if p := lintAtlasSum(sum, []string{"a.sql", "b.sql"}); len(p) != 0 {
		t.Fatalf("unexpected problems: %v", p)
	}
	p := lintAtlasSum(sum, []string{"a.sql", "b.sql", "c.sql"})
	if len(p) != 1 || !strings.Contains(p[0], "does not list c.sql") {
		t.Fatalf("missing file not reported: %v", p)
	}
	p = lintAtlasSum(sum, []string{"a.sql"})
	if len(p) != 1 || !strings.Contains(p[0], "lists b.sql") {
		t.Fatalf("stale entry not reported: %v", p)
	}
	if p := lintAtlasSum("h1:abc=\ngarbage\n", nil); len(p) != 1 || !strings.Contains(p[0], "malformed") {
		t.Fatalf("malformed line not reported: %v", p)
	}
}
