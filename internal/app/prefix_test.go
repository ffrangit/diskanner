package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

func TestPrefixMatchesFullRankings(t *testing.T) {
	ctx := t.Context()
	index := store.NewLive(0)
	root, err := index.Append(0, "/", analysis.Directory, analysis.Sizes{})
	must(t, err)
	appendFiles := func(start, end int, mixed bool) {
		t.Helper()
		for i := start; i < end; i++ {
			value := uint64(i % 35)
			sizes := analysis.Sizes{Allocated: value, Apparent: value}
			if mixed {
				sizes.Apparent = uint64(i%27) * 47
			}
			_, err := index.Append(root, fmt.Sprintf("f%04d", 9999-i), analysis.File, sizes)
			must(t, err)
		}
	}
	appendFiles(0, 1500, false)
	views := []listingKey{
		{order: Largest},
		{order: Smallest},
		{order: Name, filter: Files, search: "f8"},
		{order: Name, filter: Directories},
	}
	prior := make([]*Listing, len(views))
	for revision := 1; revision <= 4; revision++ {
		switch revision {
		case 2:
			appendFiles(1500, 2200, true)
		case 3:
			index.Uncharge(820)
			dir, err := index.Append(root, "nested", analysis.Directory, analysis.Sizes{Allocated: 22})
			must(t, err)
			_, err = index.Append(dir, "sparse", analysis.File, analysis.Sizes{Apparent: 1 << 20})
			must(t, err)
		case 4:
			index.Finalize()
		}
		for i, view := range views {
			prefix := &Listing{Directory: root, Revision: uint64(revision), view: view}
			prefix.leading(ctx, index, 128, prior[i])
			raw, _ := captureChildren(ctx, index, root, nil)
			full := &Listing{Directory: root, raw: raw, view: view, order: rank(ctx, raw, view, [2]ordering{}, 0)}
			for _, metric := range []Metric{Allocated, Apparent} {
				got, want := prefix.WithMetric(metric), full.WithMetric(metric)
				if got.Len() != want.Len() || got.Available() != min(128, want.Len()) {
					t.Fatalf("wrong prefix count in revision %d metric %s", revision, metric)
				}
				for pos := 0; pos < got.Available(); pos++ {
					a, _ := got.At(pos)
					b, _ := want.At(pos)
					if a != b || got.Detail(a.ID) != want.Detail(b.ID) {
						t.Fatalf("different row or detail in revision %d metric %s position %d: %+v vs %+v", revision, metric, pos, a, b)
					}
				}
			}
			prior[i] = prefix
		}
	}
}

func TestListingRejectsEqualRevisionFromAnotherJob(t *testing.T) {
	session := NewSession(t.Context(), scan.Options{})
	scan := func(name string) *Job {
		t.Helper()
		root := t.TempDir()
		must(t, os.WriteFile(filepath.Join(root, name), []byte(name), 0600))
		job := session.Start(Target{Path: root})
		session.Finish(job.Run())
		return job
	}
	q := Query{Directory: store.Root, Refresh: true}
	before := scan("first").List(t.Context(), q)
	next := scan("second")
	if fresh := next.List(t.Context(), q); fresh.Revision != before.Revision {
		t.Fatal("expected colliding revisions")
	}
	q.Previous, q.Since, q.Refresh = before, before.Revision, false
	got := next.List(t.Context(), q)
	if got == nil {
		t.Fatal("foreign revision suppressed a new snapshot")
	}
	row, ok := got.At(0)
	if !ok || row.Name != "second" || got.Detail(row.ID).Path != filepath.Join(next.Target.Path, "second") {
		t.Fatalf("foreign projection was reused: %+v", row)
	}
}

func TestListCacheEvictsByUseAndBytes(t *testing.T) {
	makeList := func(id store.ID, capacity int) *Listing {
		return &Listing{Directory: id, raw: &observations{},
			order: [2]ordering{{rows: make([]uint32, 1, capacity)}}}
	}
	var cache ListCache
	for i := 1; i <= listCacheLimit; i++ {
		cache.Put(makeList(store.ID(i), 1))
	}
	cache.Get(1)
	cache.Put(makeList(listCacheLimit+1, 1))
	if cache.Get(2) != nil || cache.Get(1) == nil {
		t.Fatal("recently used directory was not protected from eviction")
	}

	// Capacity is retained memory even when only one rank is populated.
	wide := int(ListCacheBudget/8) + 1
	cache.Put(makeList(100, wide))
	cache.Put(makeList(101, wide))
	if cache.Get(100) != nil || cache.Get(101) == nil || cache.Bytes() > ListCacheBudget {
		t.Fatal("retained byte limit did not evict an older projection")
	}
}
