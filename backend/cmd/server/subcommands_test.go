package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vaultrotate"
)

func TestDispatch(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		handled bool
		wantErr string
		rest    []string
	}{
		{name: "no args starts server", args: nil},
		{name: "flags only start server", args: []string{"-h"}},
		{name: "rotate", args: []string{"rotate-vault-key", "--apply"}, handled: true, rest: []string{"--apply"}},
		{name: "migrate", args: []string{"migrate"}, handled: true, rest: []string{}},
		{name: "unknown command", args: []string{"rotate-vault-keys"}, wantErr: "unknown command"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sub, rest, handled, err := dispatch(tc.args)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || handled != tc.handled || (sub != nil) != tc.handled {
				t.Fatalf("handled=%v sub=%v err=%v", handled, sub != nil, err)
			}
			if strings.Join(rest, " ") != strings.Join(tc.rest, " ") {
				t.Fatalf("rest = %v, want %v", rest, tc.rest)
			}
		})
	}
}

func TestParseRotateFlags(t *testing.T) {
	f, err := parseRotateFlags([]string{"--apply", "--include-plaintext"}, io.Discard)
	if err != nil || !f.apply || !f.includePlaintext {
		t.Fatalf("flags = %+v, %v", f, err)
	}
	f, err = parseRotateFlags(nil, io.Discard)
	if err != nil || f.apply || f.includePlaintext {
		t.Fatalf("defaults = %+v, %v", f, err)
	}
	if _, err := parseRotateFlags([]string{"stray"}, io.Discard); err == nil {
		t.Fatal("stray positional argument must be rejected")
	}
	if _, err := parseRotateFlags([]string{"--nope"}, io.Discard); err == nil {
		t.Fatal("unknown flag must be rejected")
	}
}

type fakeRunner struct {
	calls []vaultrotate.Options
	rep   vaultrotate.Report
	err   error
}

func (f *fakeRunner) run(_ context.Context, o vaultrotate.Options) (vaultrotate.Report, error) {
	f.calls = append(f.calls, o)
	rep := f.rep
	rep.Applied = o.Apply
	return rep, f.err
}

func legacyReport() vaultrotate.Report {
	return vaultrotate.Report{
		Before:  map[string]int{"v0": 3},
		After:   map[string]int{"v1": 3},
		Rotated: 3,
	}
}

func TestRotateDryRunNeverApplies(t *testing.T) {
	r := &fakeRunner{rep: legacyReport()}
	var out bytes.Buffer
	if err := rotateVaultKey(context.Background(), r.run, "v1", true, rotateFlags{}, &out); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || r.calls[0].Apply {
		t.Fatalf("dry run must call once without Apply: %+v", r.calls)
	}
	for _, want := range []string{"v0=3", "v1=3", "dry run", "--apply"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
}

func TestRotateApplyDryRunsFirstThenWrites(t *testing.T) {
	r := &fakeRunner{rep: legacyReport()}
	var out bytes.Buffer
	if err := rotateVaultKey(context.Background(), r.run, "v1", true, rotateFlags{apply: true, includePlaintext: true}, &out); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 || r.calls[0].Apply || !r.calls[1].Apply {
		t.Fatalf("want dry run then apply, got %+v", r.calls)
	}
	if !r.calls[0].IncludePlaintext || !r.calls[1].IncludePlaintext {
		t.Fatal("include-plaintext must reach both runs")
	}
	if !strings.Contains(out.String(), "applied: 3 row(s)") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestRotateApplyRefusedWithoutPrevious(t *testing.T) {
	r := &fakeRunner{rep: legacyReport()}
	var out bytes.Buffer
	err := rotateVaultKey(context.Background(), r.run, "v1", false, rotateFlags{apply: true}, &out)
	if err == nil || !strings.Contains(err.Error(), "CREDENTIAL_ENCRYPTION_KEY_PREVIOUS") {
		t.Fatalf("want refusal, got %v", err)
	}
	for _, c := range r.calls {
		if c.Apply {
			t.Fatal("must not run an apply pass when refusing")
		}
	}
}

func TestRotateApplyAllowedWithoutPreviousWhenAlreadyPrimary(t *testing.T) {
	r := &fakeRunner{rep: vaultrotate.Report{
		Before: map[string]int{"v1": 2, vaultrotate.PlaintextBucket: 1},
		After:  map[string]int{"v1": 2, vaultrotate.PlaintextBucket: 1},
	}}
	var out bytes.Buffer
	if err := rotateVaultKey(context.Background(), r.run, "v1", false, rotateFlags{apply: true}, &out); err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
}

func TestRotatePrintsCountsEvenOnFailure(t *testing.T) {
	boom := errors.New("workflow_credentials row abc: decrypt failed")
	r := &fakeRunner{rep: legacyReport(), err: boom}
	var out bytes.Buffer
	err := rotateVaultKey(context.Background(), r.run, "v1", true, rotateFlags{apply: true}, &out)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out.String(), "v0=3") {
		t.Fatalf("counts not printed:\n%s", out.String())
	}
	if len(r.calls) != 1 {
		t.Fatalf("a failing dry run must stop before applying: %+v", r.calls)
	}
}

func TestFormatCounts(t *testing.T) {
	if got := formatCounts(nil); got != "(none)" {
		t.Fatal(got)
	}
	if got := formatCounts(map[string]int{"v1": 2, "v0": 1, "gone": 0}); got != "v0=1, v1=2" {
		t.Fatal(got)
	}
}

func TestRunMigrateRejectsArguments(t *testing.T) {
	if err := runMigrate(context.Background(), []string{"--down"}, io.Discard); err == nil {
		t.Fatal("migrate must reject arguments")
	}
}

func TestRotateHintsAtMissingPreviousKey(t *testing.T) {
	r := &fakeRunner{rep: legacyReport(), err: vault.ErrUnknownKey}
	err := rotateVaultKey(context.Background(), r.run, "v1", false, rotateFlags{}, io.Discard)
	if !errors.Is(err, vault.ErrUnknownKey) || !strings.Contains(err.Error(), "CREDENTIAL_ENCRYPTION_KEY_PREVIOUS") {
		t.Fatalf("err = %v", err)
	}
	err = rotateVaultKey(context.Background(), r.run, "v1", true, rotateFlags{}, io.Discard)
	if strings.Contains(err.Error(), "CREDENTIAL_ENCRYPTION_KEY_PREVIOUS") {
		t.Fatalf("hint must only appear when no previous key is configured: %v", err)
	}
}
