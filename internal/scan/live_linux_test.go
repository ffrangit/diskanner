package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan/linuxfs"
	"github.com/ffrangit/diskanner/internal/store"
)

func TestLivePublishesBeforeTraversalCompletes(t *testing.T) {
	root := t.TempDir()
	must(t, os.WriteFile(filepath.Join(root, "one"), []byte("one"), 0600))
	must(t, os.WriteFile(filepath.Join(root, "two"), []byte("two"), 0600))
	n, err := linuxfs.Root(root)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	live := NewLive(Options{})
	boundary := linuxfs.NewBoundary(n.Metadata)
	paused, resume := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	})
	done := make(chan error, 1)
	go func() {
		var opened int
		w := walk{
			Session: live.session, live: live, owners: make(analysis.Owners),
			openChild: func(parent int, name string) (linuxfs.Node, error) {
				opened++
				if opened == 2 {
					close(paused)
					<-resume
				}
				return boundary.Child(parent, name)
			},
		}
		err := w.visit(ctx, 0, root, n, 0)
		live.begin()
		live.session.Index.Finalize()
		live.end()
		done <- err
	}()
	select {
	case <-paused:
	case err := <-done:
		t.Fatalf("traversal ended before it could publish: %v", err)
	}

	var revision uint64
	live.Read(func(session *Session, current uint64) {
		revision = current
		entry, ok := session.Index.Entry(store.Root)
		if !ok || current == 0 || session.Index.Len() != 2 || entry.Total.Apparent != entry.Own.Apparent+3 {
			t.Fatalf("inconsistent live revision %d: %+v", current, entry)
		}
	})
	cancel()
	close(resume)
	// An in-flight observation may finish after cancellation.
	err = <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	live.Read(func(session *Session, current uint64) {
		entry, _ := session.Index.Entry(store.Root)
		if current <= revision || !entry.Partial || entry.Total.Apparent < entry.Own.Apparent+3 {
			t.Fatal(current, entry)
		}
	})
}

func TestLiveFinalAccountingMatchesCLI(t *testing.T) {
	path := fixture(t)
	want, err := Run(t.Context(), path, Options{})
	must(t, err)
	live := NewLive(Options{})
	got, err := live.Run(t.Context(), path)
	must(t, err)
	wanted := entries(t, want, path)
	actual := entries(t, got, path)
	for name, w := range wanted {
		a := actual[name]
		if w.Own != a.Own || w.Total != a.Total || w.Charged != a.Charged || w.Partial != a.Partial {
			t.Fatalf("%q: live %+v, CLI %+v", name, a, w)
		}
	}
	if len(wanted) != len(actual) || got.Issues != want.Issues || got.SkippedMounts != want.SkippedMounts {
		t.Fatal("sessions differ")
	}
}
