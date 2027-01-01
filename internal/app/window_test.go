package app

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/store"
)

type interruptedRead struct {
	context.Context
	stop   context.CancelFunc
	checks int
}

func (c *interruptedRead) Err() error {
	c.checks--
	if c.checks == 0 {
		c.stop()
	}
	return c.Context.Err()
}

func TestWindowsMatchFullRanking(t *testing.T) {
	ctx := t.Context()
	index := store.NewLive(0)
	root, err := index.Append(0, "/", analysis.Directory, analysis.Sizes{})
	must(t, err)
	for i := range 1600 {
		kind := analysis.File
		if i%19 == 0 {
			kind = analysis.Directory
		}
		name := fmt.Sprintf("%c-%04d", 'a'+rune(i%3), (i*971)%1600)
		sizes := analysis.Sizes{Allocated: uint64(i%11) * 4096, Apparent: uint64(i%23) * 19}
		if i%17 == 0 {
			sizes.Missing = analysis.MissingAllocated
		}
		id, err := index.Append(root, name, kind, sizes)
		must(t, err)
		if i%7 == 0 {
			index.Report(id, store.ReadError)
		}
	}
	// Identical names and sizes exercise the final ID tie-breaker.
	for range 35 {
		_, err := index.Append(root, "a-tie", analysis.File, analysis.Sizes{})
		must(t, err)
	}

	for _, view := range []listingKey{
		{order: Largest}, {order: Smallest}, {order: Name}, {order: Largest, search: "a-"},
		{order: Smallest, filter: Directories}, {order: Name, filter: Files, search: "b-"}, {issues: true},
	} {
		raw, _ := captureChildren(ctx, index, root, nil)
		if view.issues {
			raw = captureIssues(ctx, index, 1)
		}
		full := &Listing{Directory: root, view: view, Revision: 1, Issues: 1, raw: raw,
			order: rank(ctx, raw, view, [2]ordering{}, 0)}
		tail := &Listing{Directory: root, view: view, Revision: 1, Issues: 1}
		tail.edgeWindow(ctx, index, 64, true, nil)
		for _, metric := range []Metric{Allocated, Apparent} {
			expected := full.WithMetric(metric)
			assertRanks(t, tail.WithMetric(metric), expected)
			for _, wanted := range []int{0, expected.Len() / 2, expected.Len() - 1} {
				anchor, ok := expected.At(wanted)
				if !ok {
					t.Fatal("missing fixture anchor")
				}
				other := 1 - metric
				window := &Listing{Directory: root, view: view, Revision: 1, Issues: 1, metric: metric}
				window.projectWindow(ctx, index, Query{Prefix: 64, Anchor: anchor.ID, Metric: metric, Delta: 20}, tail)
				assertRanks(t, window, expected)
				assertRanks(t, window.WithMetric(other), full.WithMetric(other))
				if actual, ok := window.Position(anchor.ID); !ok || actual != wanted {
					t.Fatalf("anchor got rank %d, want %d", actual, wanted)
				}
			}
		}
	}
}

func assertRanks(t *testing.T, got, want *Listing) {
	t.Helper()
	start, end := got.Bounds()
	if got.Len() != want.Len() || start < 0 || end > got.Len() || end-start == 0 ||
		!slices.Equal(got.Page(start, end-start), want.Page(start, end-start)) {
		t.Fatalf("wrong window [%d,%d) of %d, expected %d rows", start, end, got.Len(), want.Len())
	}
	for at := start; at < end; at++ {
		row, _ := got.At(at)
		rank, ok := got.Position(row.ID)
		if !ok || rank != at || got.Detail(row.ID) != want.Detail(row.ID) {
			t.Fatalf("rank or detail mismatch at %d for %q", at, row.Name)
		}
	}
	if _, ok := got.At(start - 1); ok {
		t.Fatal("rank before the window was available")
	}
	if _, ok := got.At(end); ok {
		t.Fatal("rank after the window was available")
	}
}

func TestWindowRevalidatesAppendsEditsAndCancellation(t *testing.T) {
	ctx := t.Context()
	index := store.NewLive(0)
	root, err := index.Append(0, "/", analysis.Directory, analysis.Sizes{})
	must(t, err)
	var pivot store.ID
	for i := range 1300 {
		id, err := index.Append(root, fmt.Sprintf("f-%04d", 9999-i), analysis.File,
			analysis.Sizes{Allocated: uint64(i % 11), Apparent: uint64(i % 31)})
		must(t, err)
		if i == 999 {
			pivot = id
		}
	}
	view := listingKey{order: Smallest}
	old := &Listing{Directory: root, view: view, Revision: 1}
	old.edgeWindow(ctx, index, 64, true, nil)
	_, err = index.Append(root, "later", analysis.File, analysis.Sizes{Allocated: 512, Apparent: 1024})
	must(t, err)
	later := &Listing{Directory: root, view: view, Revision: 2}
	later.edgeWindow(ctx, index, 64, true, old)
	want := func() *Listing {
		raw, _ := captureChildren(ctx, index, root, nil)
		return &Listing{Directory: root, view: view, raw: raw, order: rank(ctx, raw, view, [2]ordering{}, 0)}
	}
	assertRanks(t, later, want())
	index.Uncharge(pivot)
	changed := &Listing{Directory: root, view: view, Revision: 3}
	changed.projectWindow(ctx, index, Query{Prefix: 64, Anchor: pivot, Delta: -17}, later)
	assertRanks(t, changed, want())
	if changed.WithMetric(Apparent).Available() != 0 {
		t.Fatal("the alternate window was carried across revisions")
	}
	cancelled, stop := context.WithCancel(ctx)
	defer stop()
	discarded := &Listing{Directory: root, view: view, Revision: 3}
	discarded.projectWindow(&interruptedRead{Context: cancelled, stop: stop, checks: 3}, index,
		Query{Prefix: 64, Anchor: pivot}, nil)
	if discarded.raw != nil || cancelled.Err() != context.Canceled {
		t.Fatal("ranking interrupted during traversal published a window")
	}
}

// Keep the number of issues and returned ranks fixed while growing the index.
func BenchmarkIssueWindow(b *testing.B) {
	const issues, limit = 800, 128
	for _, files := range []int{10_000, 1_000_000} {
		b.Run(fmt.Sprintf("index-%d", files), func(b *testing.B) {
			index := store.New(0)
			root, err := index.Append(0, "/", analysis.Directory, analysis.Sizes{})
			if err != nil {
				b.Fatal(err)
			}
			for i := range files {
				id, err := index.Append(root, "file", analysis.File, analysis.Sizes{})
				if err != nil {
					b.Fatal(err)
				}
				if i < issues {
					index.Report(id, store.ReadError)
				}
			}
			b.ReportAllocs()
			var retained uint64
			for b.Loop() {
				list := &Listing{Directory: root, Issues: issues, view: listingKey{issues: true}}
				list.edgeWindow(b.Context(), index, limit, true, nil)
				start, end := list.Bounds()
				row, ok := list.At(issues - 1)
				if list.Len() != issues || start != issues-limit || end != issues ||
					!ok || row.ID != root+issues || row.Issue != store.ReadError {
					b.Fatal("incorrect Issues window")
				}
				retained = list.QueryBytes()
			}
			b.ReportMetric(float64(retained), "query-retained-B")
			b.ReportMetric(float64(index.ReservedBytes()), "index-B")
		})
	}
}
