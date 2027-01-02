package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

func TestSessionLifecycle(t *testing.T) {
	root := t.TempDir()
	s := NewSession(t.Context(), scan.Options{})
	first := s.Start(Target{Path: root})
	if first == nil || s.Status != Scanning {
		t.Fatal(s)
	}
	if queued := s.Start(Target{Path: root, Scope: Directory}); queued != nil || s.Status != Cancelling {
		t.Fatal("replacement should wait for cancellation")
	}
	if result := s.Finish(Finished{Generation: first.Generation + 10, Status: Failed}); result != nil || s.Status != Cancelling {
		t.Fatal("stale completion changed the active scan")
	}
	cancelled := first.Run()
	if cancelled.Status != Cancelled {
		t.Fatal(cancelled)
	}
	second := s.Finish(cancelled)
	if second == nil || second.Generation == first.Generation || s.Status != Scanning {
		t.Fatal("queued scan did not start")
	}
	result := second.Run()
	s.Finish(result)
	if s.Status != Complete || result.Err != nil {
		t.Fatal(result)
	}
	mismatch := s.Start(Target{Path: root, Scope: File}).Run()
	s.Finish(mismatch)
	if s.Status != Failed || s.Err == nil {
		t.Fatal("file scope accepted a directory")
	}
}

func TestDirectoryQueryAndNavigation(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "nested")
	must(t, os.Mkdir(dir, 0700))
	for i := range 300 {
		path := filepath.Join(root, fmt.Sprintf("z%03d", i))
		must(t, os.WriteFile(path, nil, 0600))
	}
	big := filepath.Join(dir, "Bigger")
	must(t, os.WriteFile(big, nil, 0600))
	must(t, os.Truncate(big, 1<<20))
	must(t, os.WriteFile(filepath.Join(root, "SMALL"), []byte("abc"), 0600))

	s := NewSession(t.Context(), scan.Options{})
	job := s.Start(Target{Path: root})
	s.Finish(job.Run())
	q := Query{Directory: store.Root, Metric: Apparent, Refresh: true}
	list := job.List(t.Context(), q)
	if list == nil || list.Len() != 302 || list.Entries != 304 || list.Page(0, 1)[0].Name != "nested" ||
		len(list.Page(299, 100)) != 3 || list.Page(-1, 1) != nil {
		t.Fatal("unexpected query result")
	}

	nav := NewNavigation()
	nav.Select(list, 45, 12)
	before := nav.Position()
	nested := list.Page(0, 1)[0].ID
	nav.Open(nested)
	nestedList := job.List(t.Context(), Query{Directory: nested, Metric: Apparent, Refresh: true})
	nav.Restore(nestedList, 12)
	if nestedList.Len() != 1 || nestedList.Trail[0].ID != store.Root ||
		len(nestedList.Trail) != 2 || nav.Position().Selected != nestedList.Page(0, 1)[0].ID {
		t.Fatal("child navigation failed")
	}
	nav.Open(store.Root)
	nav.Restore(list, 12)
	if nav.Position() != before {
		t.Fatal("selection or scroll offset lost")
	}
	q.Order = Name
	ordered := job.List(t.Context(), q)
	nav.Restore(ordered, 12)
	if nav.Position().Selected != before.Selected {
		t.Fatal("sort changed selection identity")
	}
	q.Search = "small"
	q.Filter = Files
	q.Order = Smallest
	filtered := job.List(t.Context(), q)
	if filtered.Len() != 1 || filtered.Page(0, 1)[0].Name != "SMALL" {
		t.Fatal("local case-insensitive search failed")
	}
	q.Search = "Bigger"
	if job.List(t.Context(), q).Len() != 0 {
		t.Fatal("search crossed directory boundary")
	}
	q.Since, q.Refresh = list.Revision, false
	if job.List(t.Context(), q) != nil {
		t.Fatal("unchanged revision produced a new result")
	}
}

func TestPartialAndIssuesQueries(t *testing.T) {
	root := t.TempDir()
	deep := root
	for range 130 {
		deep = filepath.Join(deep, "d")
		must(t, os.Mkdir(deep, 0700))
	}
	s := NewSession(t.Context(), scan.Options{})
	job := s.Start(Target{Path: root})
	s.Finish(job.Run())
	if s.Status != Partial {
		t.Fatal(s.Status)
	}
	list := job.List(t.Context(), Query{Directory: store.Root, Issues: true, Refresh: true})
	row := list.Page(0, 1)[0]
	if list.Len() != 1 || row.Issue != store.DepthLimit || list.Issues != 1 || !list.Root.Partial {
		t.Fatal(row, list.Issues)
	}
	detail := list.Detail(row.ID)
	if detail.Entry.Kind != analysis.Directory || detail.Entry.Issue != row.Issue {
		t.Fatal(detail)
	}
	limited := NewSession(t.Context(), scan.Options{IndexBudget: 1})
	result := limited.Start(Target{Path: root}).Run()
	if result.Status != Failed || !errors.Is(result.Err, store.ErrLimit) {
		t.Fatal(result)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
