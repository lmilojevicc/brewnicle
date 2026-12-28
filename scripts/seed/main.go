// Command seed maintains the package dates bundled in the binary.
//
//	go run ./scripts/seed           extend the bundled dates to the current tips
//	go run ./scripts/seed -verify   recompute them from complete Git history
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/lmilojevicc/brewnicle/internal/history"
	"github.com/lmilojevicc/brewnicle/internal/seed"
)

func main() {
	out := flag.String("out", "internal/seed/dates.gz", "seed file to write")
	verify := flag.Bool("verify", false, "compare the bundled dates with full history scans (slow, downloads over 1 GB)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	run := func() error { return update(ctx, *out) }
	if *verify {
		run = func() error { return verifyBundled(ctx) }
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "seed:", err)
		os.Exit(1)
	}
}

func update(ctx context.Context, out string) error {
	base, err := seed.Load()
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp("", "brewnicle-seed-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(root) }()
	cache := history.Cache{Boundary: root, Root: filepath.Join(root, "git"), Git: history.ExecGit{}, Scanner: history.Scanner{}}
	prepared, err := cache.PrepareAll(ctx, base, func(detail string) { fmt.Println(detail) })
	if err != nil {
		return err
	}
	var encoded bytes.Buffer
	if err = seed.Encode(&encoded, prepared.State); err != nil {
		return err
	}
	if err = os.WriteFile(out, encoded.Bytes(), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s: %d core and %d cask dates, %d bytes\n", out, len(prepared.State.Core.Events), len(prepared.State.Cask.Events), encoded.Len())
	return nil
}

func verifyBundled(ctx context.Context) error {
	bundled, err := seed.Load()
	if err != nil {
		return err
	}
	root, err := os.MkdirTemp("", "brewnicle-seed-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(root) }()
	for _, want := range []history.RepoState{bundled.Core, bundled.Cask} {
		fmt.Printf("%s: cloning and scanning complete history up to %s\n", want.Repo, want.TipOID)
		repo := filepath.Join(root, string(want.Repo)+".git")
		if _, err = (history.ExecGit{}).Run(ctx, "", "clone", "--quiet", "--bare", "--single-branch", "--branch", strings.TrimPrefix(want.BranchRef, "refs/heads/"), "--filter=blob:none", want.RemoteURL, repo); err != nil {
			return err
		}
		got, err := (history.Scanner{}).Scan(ctx, repo, history.Revision{ToOID: want.TipOID}, want.Repo)
		if err != nil {
			return err
		}
		if err = compare(want.Events, got); err != nil {
			return fmt.Errorf("%s: %w", want.Repo, err)
		}
		fmt.Printf("%s: all %d dates match\n", want.Repo, len(got))
	}
	return nil
}

func compare(bundled, scanned map[string]time.Time) error {
	for id, at := range scanned {
		if !bundled[id].Equal(at) {
			return fmt.Errorf("bundled date for %s is %v, history says %v", id, bundled[id], at)
		}
	}
	if len(bundled) != len(scanned) {
		return fmt.Errorf("bundled %d dates, history has %d", len(bundled), len(scanned))
	}
	return nil
}
