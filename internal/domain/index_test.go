package domain

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

func indexFixture(n int, now time.Time) []Package {
	kinds := []Kind{KindFormula, KindCask, KindFont}
	packages := make([]Package, n)
	for i := range packages {
		packages[i] = Package{Name: fmt.Sprintf("Pkg-%d", i*7919%(n/2+1)), Kind: kinds[i%3], Description: fmt.Sprintf("Tool Ünit %d", i%97)}
		if i%11 != 0 {
			at := now.Add(-time.Duration(i*104729%(500*24)) * time.Hour)
			packages[i].AddedAt = &at
		}
	}
	return packages
}

// TestIndexMatchesDirectFiltering checks every constraint combination against
// an independent straightforward implementation.
func TestIndexMatchesDirectFiltering(t *testing.T) {
	now := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	packages := indexFixture(600, now)
	original := append([]Package(nil), packages...)
	index := NewIndex(packages)
	for _, mode := range append([]SortMode{"invalid"}, SortModes...) {
		for _, r := range Ranges {
			for _, kind := range KindFilters {
				for _, query := range []string{"", " pkg-1 ", "ÜNIT 9", "missing"} {
					want := []Package{}
					q := strings.ToLower(strings.TrimSpace(query))
					d, bounded := r.Duration()
					for _, p := range packages {
						if (kind == KindFilterAll || string(kind) == string(p.Kind)) &&
							(!bounded || p.AddedAt != nil && !p.AddedAt.Before(now.Add(-d))) &&
							strings.Contains(strings.ToLower(p.Name)+"\n"+strings.ToLower(p.Description), q) {
							want = append(want, p)
						}
					}
					sort.SliceStable(want, func(i, j int) bool { return comparePackages(&want[i], &want[j], mode) < 0 })
					if got := index.Filter(r, kind, query, mode, now); !reflect.DeepEqual(got, want) {
						t.Fatalf("%s %s %s %q: got %d packages, want %d", mode, r, kind, query, len(got), len(want))
					}
				}
			}
		}
	}
	if !reflect.DeepEqual(packages, original) {
		t.Fatal("index changed its source")
	}
}

func BenchmarkIndexKeystroke(b *testing.B) {
	now := time.Now()
	index := NewIndex(indexFixture(16000, now))
	for _, query := range []string{"", "t", "pkg-12"} {
		b.Run("q="+query, func(b *testing.B) {
			for b.Loop() {
				index.Filter(RangeAll, KindFilterAll, query, DefaultSortMode, now)
			}
		})
	}
}
