package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"

	"github.com/abubakarsiddik31/golem-chatbot/internal/config"
	"github.com/abubakarsiddik31/golem-chatbot/internal/storage"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vault"
	"github.com/abubakarsiddik31/golem-chatbot/internal/vaultrotate"
)

type subcommand func(ctx context.Context, args []string, stdout io.Writer) error

var subcommands = map[string]subcommand{
	"migrate":          runMigrate,
	"rotate-vault-key": runRotateVaultKey,
}

const subcommandUsage = "usage: server [migrate | rotate-vault-key [--apply] [--include-plaintext]]"

// dispatch decides whether args name an operator subcommand. handled is false
// when the process should start the HTTP server; an unknown bare word is an
// error so a typo never boots a server.
func dispatch(args []string) (sub subcommand, rest []string, handled bool, err error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return nil, nil, false, nil
	}
	sub, ok := subcommands[args[0]]
	if !ok {
		return nil, nil, false, fmt.Errorf("unknown command %q\n%s", args[0], subcommandUsage)
	}
	return sub, args[1:], true, nil
}

func runSubcommand(sub subcommand, args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := sub(ctx, args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

func runMigrate(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) > 0 {
		return fmt.Errorf("migrate takes no arguments, got %q", args[0])
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	pool, err := storage.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()
	if err := storage.Migrate(ctx, pool); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "migrations applied")
	return nil
}

type rotateFlags struct {
	apply            bool
	includePlaintext bool
}

func parseRotateFlags(args []string, stderr io.Writer) (rotateFlags, error) {
	var f rotateFlags
	fs := flag.NewFlagSet("rotate-vault-key", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&f.apply, "apply", false, "write the re-encrypted rows (default is a dry run)")
	fs.BoolVar(&f.includePlaintext, "include-plaintext", false, "also encrypt legacy plaintext rows")
	if err := fs.Parse(args); err != nil {
		return rotateFlags{}, err
	}
	if fs.NArg() > 0 {
		return rotateFlags{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return f, nil
}

func runRotateVaultKey(ctx context.Context, args []string, stdout io.Writer) error {
	f, err := parseRotateFlags(args, os.Stderr)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	ring, err := cfg.VaultRing()
	if err != nil {
		return fmt.Errorf("vault keys: %w", err)
	}
	pool, err := storage.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	run := func(ctx context.Context, o vaultrotate.Options) (vaultrotate.Report, error) {
		return vaultrotate.Run(ctx, pool, ring, o)
	}
	return rotateVaultKey(ctx, run, ring.PrimaryID(), len(cfg.CredentialEncryptionKeyPrevious) > 0, f, stdout)
}

type rotateRunner func(context.Context, vaultrotate.Options) (vaultrotate.Report, error)

func rotateVaultKey(ctx context.Context, run rotateRunner, primaryID string, havePrevious bool, f rotateFlags, out io.Writer) error {
	dry, err := run(ctx, vaultrotate.Options{IncludePlaintext: f.includePlaintext})
	fmt.Fprintf(out, "primary key id: %s\nrows per key id before: %s\n", primaryID, formatCounts(dry.Before))
	if err != nil {
		if !havePrevious && errors.Is(err, vault.ErrUnknownKey) {
			return fmt.Errorf("%w (CREDENTIAL_ENCRYPTION_KEY_PREVIOUS is empty; add the key that wrote these rows)", err)
		}
		return err
	}
	if dry.SkippedPlaintext > 0 {
		fmt.Fprintf(out, "plaintext rows skipped: %d (use --include-plaintext to encrypt them)\n", dry.SkippedPlaintext)
	}

	if !f.apply {
		fmt.Fprintf(out, "dry run: %d row(s) would be re-encrypted under %s; rows per key id after: %s\nre-run with --apply to write\n",
			dry.Rotated, primaryID, formatCounts(dry.After))
		return nil
	}
	if err := checkApply(dry, primaryID, havePrevious); err != nil {
		return err
	}
	rep, err := run(ctx, vaultrotate.Options{Apply: true, IncludePlaintext: f.includePlaintext})
	if err != nil {
		return fmt.Errorf("rotation rolled back, no rows were changed: %w", err)
	}
	fmt.Fprintf(out, "applied: %d row(s) re-encrypted under %s\nrows per key id after: %s\n", rep.Rotated, primaryID, formatCounts(rep.After))
	return nil
}

// checkApply refuses a write run when rows sit under other key ids but no
// previous keys are configured: the run could only fail, or mask a
// misconfigured rotation.
func checkApply(dry vaultrotate.Report, primaryID string, havePrevious bool) error {
	if havePrevious {
		return nil
	}
	var others []string
	for id, n := range dry.Before {
		if n > 0 && id != primaryID && id != vaultrotate.PlaintextBucket {
			others = append(others, id)
		}
	}
	if len(others) == 0 {
		return nil
	}
	sort.Strings(others)
	return fmt.Errorf("refusing --apply: CREDENTIAL_ENCRYPTION_KEY_PREVIOUS is empty but rows exist under key id(s) %s; move the old key into CREDENTIAL_ENCRYPTION_KEY_PREVIOUS first",
		strings.Join(others, ", "))
}

func formatCounts(m map[string]int) string {
	if len(m) == 0 {
		return "(none)"
	}
	keys := make([]string, 0, len(m))
	for k, n := range m {
		if n > 0 {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return "(none)"
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", k, m[k])
	}
	return strings.Join(parts, ", ")
}
