package store

import (
	"errors"
	"testing"

	"github.com/ffrangit/diskanner/internal/analysis"
)

func TestPagingAndRollup(t *testing.T) {
	s := New(0)
	add := func(parent ID, name string) ID {
		id, err := s.Append(parent, name, analysis.File, analysis.Sizes{Allocated: 10})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	root := add(0, "/")
	a := add(root, "a")
	c := add(a, "c")
	b := add(root, "b")
	s.Uncharge(b)
	s.Report(c, PermissionDenied)
	s.Finalize()
	e, _ := s.Entry(root)
	if e.Total.Allocated != 30 || !e.Partial || s.Path(c) != "/a/c" {
		t.Fatal(e, s.Path(c))
	}
	page, next := s.Children(root, 0, 1)
	if len(page) != 1 || page[0] != a || next != b {
		t.Fatal(page, next)
	}
	page, next = s.Children(root, next, 1)
	if len(page) != 1 || page[0] != b || next != 0 {
		t.Fatal(page, next)
	}
	if page, _ := s.Children(root, c, 3); len(page) != 0 {
		t.Fatal(page)
	}
	if _, ok := s.Entry(99); ok {
		t.Fatal("invalid ID")
	}
	before := make(map[ID]Entry)
	for _, id := range []ID{root, a, b, c} {
		before[id], _ = s.Entry(id)
	}
	s.Finalize()
	for id, want := range before {
		if got, _ := s.Entry(id); got != want {
			t.Fatalf("second finalization changed entry %d: got %+v, want %+v", id, got, want)
		}
	}
}

func TestPathLess(t *testing.T) {
	for _, rootName := range []string{"/", "relative", "relative/"} {
		s := New(0)
		add := func(parent ID, name string, kind analysis.Kind) ID {
			t.Helper()
			id, err := s.Append(parent, name, kind, analysis.Sizes{})
			if err != nil {
				t.Fatal(err)
			}
			return id
		}
		root := add(0, rootName, analysis.Directory)
		dir := add(root, "a", analysis.Directory)
		left := add(root, "a-", analysis.File)
		right := add(root, "a\xff", analysis.File)
		nested := add(dir, "file", analysis.File)
		for _, a := range []ID{left, right, nested} {
			for _, b := range []ID{left, right, nested} {
				if s.PathLess(a, b) != (s.Path(a) < s.Path(b)) {
					t.Fatalf("incorrect ordering for %q and %q", s.Path(a), s.Path(b))
				}
			}
		}
		if allocations := testing.AllocsPerRun(100, func() {
			if !s.PathLess(left, right) {
				t.Fatal("incorrect sibling ordering")
			}
		}); allocations != 0 {
			t.Fatalf("sibling comparison allocated %v times", allocations)
		}
	}
}

func TestSlabBudget(t *testing.T) {
	probe := New(0)
	_, _ = probe.Append(0, "x", analysis.File, analysis.Sizes{})
	budget := probe.ReservedBytes() + chunkSize - 1
	s := New(budget)
	for i := 0; i < chunkSize; i++ {
		if _, err := s.Append(0, "x", analysis.File, analysis.Sizes{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Append(0, "x", analysis.File, analysis.Sizes{}); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	if s.ReservedBytes() != budget || s.Len() != chunkSize {
		t.Fatal(s.ReservedBytes(), s.Len())
	}
}

func TestLiveRollups(t *testing.T) {
	s := NewLive(0)
	root, _ := s.Append(0, "/", analysis.Directory, analysis.Sizes{Allocated: 10})
	dir, _ := s.Append(root, "d", analysis.Directory, analysis.Sizes{Allocated: 10})
	alias, _ := s.Append(dir, "z", analysis.File, analysis.Sizes{Allocated: 512})
	_, _ = s.Append(root, "a", analysis.File, analysis.Sizes{Allocated: 512})
	s.Uncharge(alias)
	skipped, _ := s.AppendPlaceholder(dir, "mount", analysis.Sizes{Missing: analysis.MissingAllocated})
	s.Report(skipped, SkippedMount)
	r, _ := s.Entry(root)
	d, _ := s.Entry(dir)
	if r.Total.Allocated != 532 || r.Total.Missing != 0 || r.Partial || d.Total.Allocated != 10 {
		t.Fatal(r, d)
	}
	s.Report(dir, ReadError)
	s.Finalize()
	final, _ := s.Entry(root)
	if !final.Partial || final.Total != r.Total {
		t.Fatal(final, r)
	}
}
