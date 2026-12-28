package seed

import (
	"bytes"
	"compress/gzip"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/lmilojevicc/brewnicle/internal/history"
)

func TestBundledSeedIsUsableAndRoundTrips(t *testing.T) {
	state, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// Homebrew has had far more packages than this for years; fewer means the
	// file was generated from truncated history.
	if len(state.Core.Events) < 9000 || len(state.Cask.Events) < 12000 {
		t.Fatalf("implausible seed: %d core, %d cask", len(state.Core.Events), len(state.Cask.Events))
	}
	var encoded bytes.Buffer
	if err = Encode(&encoded, state); err != nil {
		t.Fatal(err)
	}
	decoded, err := Decode(&encoded)
	if err != nil || !reflect.DeepEqual(decoded, state) {
		t.Fatalf("round trip changed the seed: %v", err)
	}
}

func TestDecodeRejectsDamagedSeeds(t *testing.T) {
	zr, err := gzip.NewReader(bytes.NewReader(bundled))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	valid := string(raw)
	core, _, _ := strings.Cut(valid, "repo\tcask")
	for name, text := range map[string]string{
		"format":     strings.Replace(valid, header, "brewnicle-seed 2", 1),
		"one repo":   core,
		"truncated":  valid[:strings.LastIndex(strings.TrimSpace(valid), "\n")],
		"date":       valid[:strings.LastIndex(valid, "\t")+1] + "soon\n",
		"trailing":   valid + "extra\t1\n",
		"repository": strings.Replace(valid, "repo\tcore", "repo\tother", 1),
	} {
		var encoded bytes.Buffer
		zw := gzip.NewWriter(&encoded)
		_, _ = io.WriteString(zw, text)
		_ = zw.Close()
		if _, err := Decode(&encoded); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := Decode(strings.NewReader("not gzip")); err == nil {
		t.Error("accepted uncompressed data")
	}
	if err := Encode(io.Discard, history.State{}); err == nil {
		t.Error("encoded incomplete history")
	}
}
