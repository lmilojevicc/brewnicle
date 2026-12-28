// Package seed ships first-add dates inside the binary so a first run only
// indexes commits made after the seed was generated. Regenerate dates.gz with
// `go run ./scripts/seed`.
package seed

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lmilojevicc/brewnicle/internal/history"
)

const header = "brewnicle-seed 1"

//go:embed dates.gz
var bundled []byte

// Load decodes and validates the bundled history.
func Load() (history.State, error) { return Decode(bytes.NewReader(bundled)) }

// Encode writes a header line, then for each repository one tab-separated
// "repo" line followed by its identifier/Unix-seconds lines in sorted order.
func Encode(w io.Writer, state history.State) error {
	if !state.CompleteCurrent() {
		return errors.New("refusing to encode incomplete history")
	}
	zw, err := gzip.NewWriterLevel(w, gzip.BestCompression)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(zw) // keeps the first write error for Flush
	_, _ = fmt.Fprintln(bw, header)
	for _, rs := range []history.RepoState{state.Core, state.Cask} {
		_, _ = fmt.Fprintf(bw, "repo\t%s\t%s\t%s\t%d\t%d\n", rs.Repo, rs.BranchRef, rs.TipOID, rs.AlgorithmVersion, len(rs.Events))
		ids := make([]string, 0, len(rs.Events))
		for id := range rs.Events {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			_, _ = fmt.Fprintf(bw, "%s\t%d\n", id, rs.Events[id].Unix())
		}
	}
	if err = bw.Flush(); err != nil {
		return err
	}
	return zw.Close()
}

// Decode reads the Encode format and rejects anything incomplete.
func Decode(r io.Reader) (history.State, error) {
	var state history.State
	zr, err := gzip.NewReader(r)
	if err != nil {
		return state, fmt.Errorf("seed: %w", err)
	}
	lines := bufio.NewScanner(zr)
	if !lines.Scan() || lines.Text() != header {
		return state, errors.New("seed: unsupported format")
	}
	for lines.Scan() {
		fields := strings.Split(lines.Text(), "\t")
		if len(fields) != 6 || fields[0] != "repo" {
			return state, fmt.Errorf("seed: malformed repository line %q", lines.Text())
		}
		algorithm, algorithmErr := strconv.Atoi(fields[4])
		count, countErr := strconv.Atoi(fields[5])
		if err = errors.Join(algorithmErr, countErr); err != nil {
			return state, fmt.Errorf("seed: %w", err)
		}
		kind := history.RepoKind(fields[1])
		rs := history.RepoState{Repo: kind, RemoteURL: history.RemoteFor(kind), BranchRef: fields[2], TipOID: fields[3], AlgorithmVersion: algorithm, Complete: true, Events: map[string]time.Time{}}
		for range count {
			if !lines.Scan() {
				return state, errors.New("seed: truncated")
			}
			id, raw, _ := strings.Cut(lines.Text(), "\t")
			seconds, parseErr := strconv.ParseInt(raw, 10, 64)
			if parseErr != nil {
				return state, fmt.Errorf("seed: %w", parseErr)
			}
			rs.Events[id] = time.Unix(seconds, 0).UTC()
		}
		if len(rs.Events) != count {
			return state, fmt.Errorf("seed: duplicate identifiers for %s", kind)
		}
		state.SetRepo(kind, rs)
	}
	if err = lines.Err(); err != nil {
		return state, fmt.Errorf("seed: %w", err)
	}
	if !state.CompleteCurrent() {
		return state, errors.New("seed: incomplete history")
	}
	return state, nil
}
