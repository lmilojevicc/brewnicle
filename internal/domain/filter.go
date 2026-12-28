package domain

import (
	"time"
)

type Range string

const (
	Range7D      Range = "7d"
	Range30D     Range = "30d"
	Range90D     Range = "90d"
	Range1Y      Range = "1y"
	RangeAll     Range = "all"
	DefaultRange       = Range30D
)

var Ranges = []Range{Range7D, Range30D, Range90D, Range1Y, RangeAll}

type KindFilter string

const (
	KindFilterAll     KindFilter = "all"
	KindFilterFormula KindFilter = "formula"
	KindFilterCask    KindFilter = "cask"
	KindFilterFont    KindFilter = "font"
	DefaultKindFilter            = KindFilterAll
)

var KindFilters = []KindFilter{KindFilterAll, KindFilterFormula, KindFilterCask, KindFilterFont}

func (f KindFilter) Valid() bool {
	switch f {
	case KindFilterAll, KindFilterFormula, KindFilterCask, KindFilterFont:
		return true
	default:
		return false
	}
}

func (f KindFilter) String() string {
	if !f.Valid() {
		return string(KindFilterAll)
	}
	return string(f)
}

func (f KindFilter) matches(kind Kind) bool {
	if !f.Valid() || f == KindFilterAll {
		return true
	}
	return string(f) == string(kind)
}

func (r Range) Duration() (time.Duration, bool) {
	switch r {
	case Range7D:
		return 7 * 24 * time.Hour, true
	case Range30D:
		return 30 * 24 * time.Hour, true
	case Range90D:
		return 90 * 24 * time.Hour, true
	case Range1Y:
		return 365 * 24 * time.Hour, true
	default:
		return 0, false
	}
}

// Filter returns the matching packages in the default order. Callers filtering
// the same packages repeatedly should keep an Index instead.
func Filter(packages []Package, r Range, kindFilter KindFilter, query string, now time.Time) []Package {
	return NewIndex(packages).Filter(r, kindFilter, query, DefaultSortMode, now)
}

func CycleRange(r Range, delta int) Range {
	idx := 0
	for i, candidate := range Ranges {
		if candidate == r {
			idx = i
			break
		}
	}
	idx = (idx + delta) % len(Ranges)
	if idx < 0 {
		idx += len(Ranges)
	}
	return Ranges[idx]
}

func CycleKindFilter(filter KindFilter, delta int) KindFilter {
	idx := 0
	for i, candidate := range KindFilters {
		if candidate == filter {
			idx = i
			break
		}
	}
	idx = (idx + delta) % len(KindFilters)
	if idx < 0 {
		idx += len(KindFilters)
	}
	return KindFilters[idx]
}
