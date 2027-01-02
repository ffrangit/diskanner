package app

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

func TestProjectionSharesLeafBlocksAndRebuildsAfterEdits(t *testing.T) {
	index := store.NewLive(0)
	root, err := index.Append(0, "/", analysis.Directory, analysis.Sizes{})
	must(t, err)
	for i := range observationBlock + 1 {
		_, err := index.Append(root, fmt.Sprintf("f%04d", i), analysis.File, analysis.Sizes{Allocated: 4, Apparent: 7})
		must(t, err)
	}
	first, _ := captureChildren(t.Context(), index, root, nil)
	extra, err := index.Append(root, "a", analysis.File, analysis.Sizes{Allocated: 8, Apparent: 1})
	must(t, err)
	next, shared := captureChildren(t.Context(), index, root, first)
	if shared != first.len || next.blocks[0] != first.blocks[0] ||
		next.blocks[1] == first.blocks[1] || first.len+1 != next.len {
		t.Fatal("append did not preserve immutable leaf blocks")
	}
	if _, ok := first.find(extra); ok {
		t.Fatal("append changed the prior observation")
	}
	index.Uncharge(extra)
	latest, shared := captureChildren(t.Context(), index, root, next)
	if shared != 0 || latest.at(latest.len-1).total != (analysis.Sizes{}) ||
		next.at(next.len-1).total.Apparent != 1 {
		t.Fatal("owner change did not invalidate the reused blocks")
	}
}

func TestRankedMetricsAndDetailStayInOneRevision(t *testing.T) {
	index := store.NewLive(0)
	root, err := index.Append(0, "/", analysis.Directory, analysis.Sizes{})
	must(t, err)
	pinned, err := index.Append(root, "directory", analysis.Directory, analysis.Sizes{Allocated: 2, Apparent: 1})
	must(t, err)
	file, err := index.Append(root, "sparse", analysis.File, analysis.Sizes{Allocated: 0, Apparent: 1000})
	must(t, err)
	raw, _ := captureChildren(t.Context(), index, root, nil)
	view := listingKey{order: Largest}
	old := &Listing{Directory: root, Entries: index.Len(), path: "/", raw: raw, view: view, order: rank(t.Context(), raw, view, [2]ordering{}, 0)}
	if old.Page(0, 1)[0].ID != pinned || old.WithMetric(Apparent).Page(0, 1)[0].ID != file {
		t.Fatal("metric switch reused an invalid order")
	}
	_, err = index.Append(pinned, "late", analysis.File, analysis.Sizes{Allocated: 24, Apparent: 24})
	must(t, err)
	current, shared := captureChildren(t.Context(), index, root, raw)
	newer := &Listing{Directory: root, Entries: index.Len(), path: "/", raw: current, view: view, order: rank(t.Context(), current, view, [2]ordering{}, 0)}
	if shared != 0 || old.Detail(pinned).Entry.Total.Allocated != 2 ||
		newer.Detail(pinned).Entry.Total.Allocated != newer.Page(0, 1)[0].Bytes ||
		newer.Detail(pinned).Entry.Own.Allocated != 2 {
		t.Fatal("detail mixed observations or replaced own bytes with totals")
	}
}

func TestOrderingStopsAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	values := make([]uint32, sortRun*20)
	for i := range values {
		values[i] = uint32(len(values) - i)
	}
	calls := 0
	sortOffsets(ctx, values, func(a, b uint32) int {
		calls++
		if calls == 20 {
			cancel()
		}
		switch {
		case a < b:
			return -1
		case a > b:
			return 1
		default:
			return 0
		}
	})
	if ctx.Err() == nil || calls >= len(values) {
		t.Fatalf("sort did not stop at a bounded run after cancellation: %d comparisons", calls)
	}
}

// BenchmarkWideListing measures query allocation separately from the index.
// Point DISKANNER_LIST_FIXTURE at an existing controlled tree.
func BenchmarkWideListing(b *testing.B) {
	path := os.Getenv("DISKANNER_LIST_FIXTURE")
	if path == "" {
		b.Skip("set DISKANNER_LIST_FIXTURE to a prepared directory")
	}
	var budget uint64
	if value := os.Getenv("DISKANNER_LIST_BUDGET"); value != "" {
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			b.Fatal(err)
		}
		budget = n
	}
	session := NewSession(b.Context(), scan.Options{IndexBudget: budget})
	job := session.Start(Target{Path: path})
	session.Finish(job.Run())
	if session.Status != Complete && session.Status != Partial {
		b.Fatal(session.Status, session.Err)
	}
	query := Query{Directory: store.Root, Order: Name, Refresh: true}
	initial := job.List(b.Context(), query)
	b.Run("Snapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			list := job.List(b.Context(), query)
			if list.Len() != initial.Len() {
				b.Fatal("incomplete listing")
			}
		}
		b.ReportMetric(float64(initial.IndexBytes), "index-B")
		b.ReportMetric(float64(initial.QueryBytes()), "query-retained-B")
	})
	b.Run("MetricSwitch", func(b *testing.B) {
		b.ReportAllocs()
		list := initial
		for b.Loop() {
			list = list.WithMetric(1 - list.metric)
			_, _ = list.At(0)
		}
	})
}

// BenchmarkDirectoryOpening separates the first ordered page from cached
// access. A run scans the fixture before timing either query.
func BenchmarkDirectoryOpening(b *testing.B) {
	path := os.Getenv("DISKANNER_LIST_FIXTURE")
	if path == "" {
		b.Skip("set DISKANNER_LIST_FIXTURE to a prepared directory")
	}
	var budget uint64
	if value := os.Getenv("DISKANNER_LIST_BUDGET"); value != "" {
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			b.Fatal(err)
		}
		budget = n
	}
	session := NewSession(b.Context(), scan.Options{IndexBudget: budget})
	job := session.Start(Target{Path: path})
	session.Finish(job.Run())
	if session.Status != Complete && session.Status != Partial {
		b.Fatal(session.Status, session.Err)
	}
	query := Query{Directory: store.Root, Order: Largest, Refresh: true, Prefix: 128}
	parent := job.List(b.Context(), query)
	var cache ListCache
	if os.Getenv("DISKANNER_LIST_CHILD") == "wide" {
		row, ok := parent.At(0)
		if !ok || row.Name != "wide" || row.Kind != analysis.Directory {
			b.Fatal("expected a parent with the wide child")
		}
		cache.Put(parent)
		query.Directory = row.ID
	}
	initial := job.List(b.Context(), query)
	cache.Put(initial)
	fullQuery := query
	fullQuery.Prefix = 0
	full := job.List(b.Context(), fullQuery)
	if full.Len() != initial.Len() {
		b.Fatal("prefix and full listing counts differ")
	}
	for _, metric := range []Metric{Allocated, Apparent} {
		want := full.WithMetric(metric)
		got := initial.WithMetric(metric)
		for i := range got.Available() {
			a, _ := got.At(i)
			both, _ := want.At(i)
			if a != both {
				b.Fatalf("wrong prefix rank %d: %+v vs %+v", i, a, both)
			}
		}
	}
	report := func(b *testing.B) {
		b.ReportMetric(float64(initial.IndexBytes), "index-B")
		b.ReportMetric(float64(initial.QueryBytes()), "query-retained-B")
		b.ReportMetric(float64(cache.Bytes()), "cache-retained-B")
	}
	b.Run("ColdPrefix", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if result := job.List(b.Context(), query); result.Available() != initial.Available() {
				b.Fatal("incomplete first page")
			}
		}
		report(b)
	})
	b.Run("ValidatedCache", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			use := query
			use.Previous = cache.Get(query.Directory)
			if result := job.List(b.Context(), use); result.Available() != initial.Available() {
				b.Fatal("incomplete cached page")
			}
		}
		report(b)
	})
	if full.Len() <= MaxWindowRows {
		return
	}
	anchor, _ := full.At(full.Len() / 2)
	for _, operation := range []struct {
		name string
		q    Query
	}{
		{"ColdTail", Query{Directory: query.Directory, Order: Largest, Refresh: true, Prefix: 128, Tail: true}},
		{"ColdAnchor", Query{Directory: query.Directory, Order: Largest, Refresh: true, Prefix: 128, Anchor: anchor.ID}},
	} {
		initialWindow := job.List(b.Context(), operation.q)
		start, end := initialWindow.Bounds()
		for rank := start; rank < end; rank++ {
			actual, _ := initialWindow.At(rank)
			want, _ := full.At(rank)
			if actual != want {
				b.Fatalf("%s: wrong row at absolute rank %d", operation.name, rank)
			}
		}
		b.Run(operation.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				observation := job.List(b.Context(), operation.q)
				low, high := observation.Bounds()
				if low != start || high != end {
					b.Fatal("query returned a different window")
				}
			}
			b.ReportMetric(float64(initialWindow.IndexBytes), "index-B")
			b.ReportMetric(float64(initialWindow.QueryBytes()), "query-retained-B")
		})
	}
}
