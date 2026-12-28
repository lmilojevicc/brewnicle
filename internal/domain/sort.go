package domain

import (
	"slices"
	"strings"
)

type SortMode string

const (
	SortNewest      SortMode = "newest"
	SortOldest      SortMode = "oldest"
	SortNameAZ      SortMode = "name-az"
	SortNameZA      SortMode = "name-za"
	DefaultSortMode          = SortNewest
)

var SortModes = []SortMode{SortNewest, SortOldest, SortNameAZ, SortNameZA}

func (mode SortMode) Valid() bool {
	switch mode {
	case SortNewest, SortOldest, SortNameAZ, SortNameZA:
		return true
	default:
		return false
	}
}

func (mode SortMode) String() string {
	switch mode {
	case SortOldest:
		return "Oldest"
	case SortNameAZ:
		return "Name A–Z"
	case SortNameZA:
		return "Name Z–A"
	default:
		return "Newest"
	}
}

func CycleSortMode(mode SortMode, delta int) SortMode {
	idx := 0
	for i, candidate := range SortModes {
		if candidate == mode {
			idx = i
			break
		}
	}
	idx = (idx + delta) % len(SortModes)
	if idx < 0 {
		idx += len(SortModes)
	}
	return SortModes[idx]
}

// SortPackages orders the supplied slice in place. Unknown dates stay last in
// both date modes; equal dates and names use deterministic name/kind ties.
// Invalid modes use Newest, matching the default filter order.
func SortPackages(packages []Package, mode SortMode) {
	compare := func(a, b *Package) int { return comparePackages(a, b, mode) }
	// Sort pointers: Package is large enough that moving values dominates.
	order := make([]*Package, len(packages))
	for i := range packages {
		order[i] = &packages[i]
	}
	if slices.IsSortedFunc(order, compare) {
		return
	}
	slices.SortStableFunc(order, compare)
	sorted := make([]Package, len(packages))
	for i, p := range order {
		sorted[i] = *p
	}
	copy(packages, sorted)
}

func comparePackages(a, b *Package, mode SortMode) int {
	if mode != SortNameAZ && mode != SortNameZA {
		switch {
		case a.AddedAt == nil && b.AddedAt != nil:
			return 1
		case a.AddedAt != nil && b.AddedAt == nil:
			return -1
		case a.AddedAt != nil && b.AddedAt != nil:
			if c := a.AddedAt.Compare(*b.AddedAt); c != 0 {
				if mode == SortOldest {
					return c
				}
				return -c
			}
		}
	}
	if c := strings.Compare(a.Name, b.Name); c != 0 {
		if mode == SortNameZA {
			return -c
		}
		return c
	}
	return strings.Compare(string(a.Kind), string(b.Kind))
}
