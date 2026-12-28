package domain

import (
	"strings"
	"time"
)

// Index answers repeated filters over one package list. It sorts once per sort
// mode and lowercases once, so a search keystroke only scans. The supplied
// packages must not change afterwards. An Index is not safe for concurrent use.
type Index struct {
	source []Package
	orders map[SortMode]*sortedPackages
}

type sortedPackages struct {
	packages []Package
	text     []searchText // parallel to packages
}

type searchText struct{ name, description string }

func NewIndex(packages []Package) *Index {
	return &Index{source: packages, orders: map[SortMode]*sortedPackages{}}
}

func (x *Index) sorted(mode SortMode) *sortedPackages {
	if !mode.Valid() {
		mode = DefaultSortMode
	}
	if order := x.orders[mode]; order != nil {
		return order
	}
	order := &sortedPackages{
		packages: append(make([]Package, 0, len(x.source)), x.source...),
		text:     make([]searchText, len(x.source)),
	}
	SortPackages(order.packages, mode)
	for i := range order.packages {
		p := &order.packages[i]
		order.text[i] = searchText{strings.ToLower(p.Name), strings.ToLower(p.Description)}
	}
	x.orders[mode] = order
	return order
}

// Filter returns the packages matching every constraint, ordered by mode. The
// result may share memory with the index, so callers must not modify it.
func (x *Index) Filter(r Range, kindFilter KindFilter, query string, mode SortMode, now time.Time) []Package {
	order := x.sorted(mode)
	q := strings.ToLower(strings.TrimSpace(query))
	d, bounded := r.Duration()
	cutoff := now.UTC().Add(-d)
	matches := make([]int32, 0, len(order.packages))
	for i := range order.packages {
		p := &order.packages[i]
		if !kindFilter.matches(p.Kind) {
			continue
		}
		if bounded && (p.AddedAt == nil || p.AddedAt.Before(cutoff)) {
			continue
		}
		if q != "" && !strings.Contains(order.text[i].name, q) && !strings.Contains(order.text[i].description, q) {
			continue
		}
		matches = append(matches, int32(i))
	}
	if len(matches) == len(order.packages) {
		return order.packages[:len(order.packages):len(order.packages)]
	}
	out := make([]Package, len(matches))
	for i, match := range matches {
		out[i] = order.packages[match]
	}
	return out
}
