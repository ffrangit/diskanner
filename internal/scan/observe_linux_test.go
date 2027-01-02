package scan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ffrangit/diskanner/internal/scan/linuxfs"
	"github.com/ffrangit/diskanner/internal/store"
	"golang.org/x/sys/unix"
)

func assertSameScan(t *testing.T, want, got *Session) {
	t.Helper()
	if got.Index.Len() != want.Index.Len() || got.Index.ReservedBytes() != want.Index.ReservedBytes() ||
		got.Issues != want.Issues || got.SkippedMounts != want.SkippedMounts {
		t.Fatalf("scan summary differs: got %d entries, %d bytes, %d issues, %d mounts; want %d, %d, %d, %d",
			got.Index.Len(), got.Index.ReservedBytes(), got.Issues, got.SkippedMounts,
			want.Index.Len(), want.Index.ReservedBytes(), want.Issues, want.SkippedMounts)
	}
	for id := store.Root; int(id) <= want.Index.Len(); id++ {
		a, _ := want.Index.Entry(id)
		b, _ := got.Index.Entry(id)
		if a != b || want.Index.Path(id) != got.Index.Path(id) {
			t.Fatalf("entry %d differs: got %+v, want %+v", id, b, a)
		}
	}
}

func enumerationNames(t *testing.T, root string) []string {
	t.Helper()
	dir, err := os.Open(root)
	must(t, err)
	names, err := dir.Readdirnames(-1)
	must(t, dir.Close())
	must(t, err)
	return names
}

func TestParallelAdmissionMatchesSequential(t *testing.T) {
	root := fixture(t)
	// Several branches contain enough entries to exercise nested DFS with
	// pending sibling observations, including cross-branch hard links.
	for i := range 8 {
		dir := filepath.Join(root, fmt.Sprintf("branch-%02d", i))
		must(t, os.Mkdir(dir, 0700))
		for j := range 8 {
			must(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d", j)), []byte("data"), 0600))
		}
		must(t, os.Link(filepath.Join(root, "z", "payload"), filepath.Join(dir, "alias")))
	}
	full, err := Run(t.Context(), root, Options{Workers: 1})
	must(t, err)
	before := countDescriptors(t)
	for _, budget := range []uint64{0, full.Index.ReservedBytes() / 2, full.Index.ReservedBytes() - 1} {
		want, wantErr := Run(t.Context(), root, Options{Workers: 1, IndexBudget: budget})
		for _, workers := range []int{2, 4, 8, MaxWorkers} {
			got, err := Run(t.Context(), root, Options{Workers: workers, IndexBudget: budget})
			if !errors.Is(err, wantErr) {
				t.Fatalf("workers %d, budget %d: got %v, want %v", workers, budget, err, wantErr)
			}
			assertSameScan(t, want, got)
			live := NewLive(Options{Workers: workers, IndexBudget: budget})
			got, err = live.Run(t.Context(), root)
			if !errors.Is(err, wantErr) {
				t.Fatalf("live workers %d, budget %d: got %v, want %v", workers, budget, err, wantErr)
			}
			assertSameScan(t, want, got)
		}
	}
	if after := countDescriptors(t); after > before {
		t.Fatalf("parallel full and budget-limited scans left %d descriptors open", after-before)
	}
}

func TestObservationRangeLayout(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e", "f", "g"}
	for _, tc := range []struct {
		name        string
		names, free int
		want        [][2]string
	}{
		{"few names", 2, 6, [][2]string{{"a"}, {"b"}}},
		{"uneven group", 5, 6, [][2]string{{"a", "b"}, {"c", "d"}, {"e"}}},
		{"ancestor slots in use", 7, 4, [][2]string{{"a", "b"}, {"c"}, {"d"}}},
		{"full group", 7, 6, [][2]string{{"a", "b"}, {"c", "d"}, {"e", "f"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := &observationPool{tasks: make(chan observationTask, 3), slots: make([]observation, 6)}
			for i := range tc.free {
				pool.free = append(pool.free, &pool.slots[i])
			}
			var ranges [][2]string
			pool.workers.Go(func() {
				for task := range pool.tasks {
					ranges = append(ranges, task.names)
					pool.group.Done()
				}
			})
			results := pool.observe(0, names[:tc.names], nil)
			pool.close()
			if !slices.Equal(ranges, tc.want) {
				t.Fatalf("ranges = %v, want %v", ranges, tc.want)
			}
			count := min(tc.names, tc.free)
			if len(results) != count || len(pool.free) != tc.free-count {
				t.Fatalf("reserved %d slots and left %d free", len(results), len(pool.free))
			}
			for i, result := range results {
				if result != &pool.slots[tc.free-count+i] {
					t.Fatalf("result slot %d is out of order", i)
				}
			}
		})
	}
}

func TestOutOfOrderObservationPreservesDepthFirstAdmission(t *testing.T) {
	root := t.TempDir()
	for i := range 7 {
		dir := filepath.Join(root, fmt.Sprintf("d%d", i))
		must(t, os.Mkdir(dir, 0700))
		for _, leaf := range []string{"leaf-a", "leaf-b"} {
			must(t, os.WriteFile(filepath.Join(dir, leaf), []byte("contents"), 0600))
		}
	}
	names := enumerationNames(t, root)
	want, err := Run(t.Context(), root, Options{})
	must(t, err)
	n, err := linuxfs.Root(root)
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	laterRange := make(chan struct{})
	open := linuxfs.NewBoundary(n.Metadata).Child
	observe := func(fd int, name string) (linuxfs.Node, error) {
		if name == names[0] {
			select {
			case <-laterRange:
			case <-ctx.Done():
				return linuxfs.Node{}, ctx.Err()
			}
		}
		node, err := open(fd, name)
		if name == names[3] {
			close(laterRange)
		}
		return node, err
	}
	got := &Session{Index: store.New(0)}
	w := walk{admission: newAdmission(got, nil), openChild: observe, pool: newObservationPool(ctx, 2, observe)}
	defer w.pool.close()
	must(t, w.visit(ctx, 0, root, n, 0))
	w.admission.finalize()
	assertSameScan(t, want, got)
}

func TestSaturatedObservationPoolCancelsAndReleasesDescriptors(t *testing.T) {
	root := t.TempDir()
	for i := range 16 {
		must(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("f%02d", i)), nil, 0600))
	}
	// Pause the last name of the first range so all slots can fill.
	blocked := enumerationNames(t, root)[1]
	before := countDescriptors(t)
	n, err := linuxfs.Root(root)
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan string, 16)
	resume := make(chan struct{})
	var once sync.Once
	borrowed := make(chan error, 1)
	open := linuxfs.NewBoundary(n.Metadata).Child
	observe := func(fd int, name string) (linuxfs.Node, error) {
		node, err := open(fd, name)
		started <- name
		if name == blocked {
			<-resume
			_, checkErr := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			borrowed <- checkErr
		}
		return node, err
	}
	live := NewLive(Options{})
	w := walk{admission: newAdmission(live.session, live), openChild: observe, pool: newObservationPool(ctx, 2, observe)}
	done := make(chan struct{})
	var scanErr error
	go func() {
		defer close(done)
		scanErr = w.visit(ctx, 0, root, n, 0)
		w.admission.finalize()
		w.pool.close()
	}()
	defer func() {
		cancel()
		once.Do(func() { close(resume) })
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("pool did not return after releasing blocked observations")
		}
	}()
	for range 4 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("the observation window did not fill")
		}
	}
	select {
	case <-started:
		t.Fatal("more work was issued without an admission slot")
	case <-time.After(10 * time.Millisecond):
	}
	live.Read(func(s *Session, _ uint64) {
		if s.Index.Len() != 1 {
			t.Errorf("published a sibling before the first observation: %d entries", s.Index.Len())
		}
	})
	cancel()
	once.Do(func() { close(resume) })
	select {
	case <-done:
		if !errors.Is(scanErr, context.Canceled) {
			t.Fatal(scanErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled scan failed to release the pool")
	}
	if err := <-borrowed; err != nil {
		t.Fatalf("worker's parent descriptor was closed: %v", err)
	}
	entry, _ := live.session.Index.Entry(store.Root)
	if !entry.Partial || live.session.Index.Len() != 1 || countDescriptors(t) > before {
		t.Fatal("cancelled scan lost partial coverage, published speculative entries, or leaked descriptors")
	}
}

func TestObservationRangeChecksCancellationBetweenNames(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d"} {
		must(t, os.WriteFile(filepath.Join(root, name), nil, 0600))
	}
	node, err := linuxfs.Root(root)
	must(t, err)
	defer node.Close()
	dir, err := node.Directory()
	must(t, err)
	defer dir.Close()
	before := countDescriptors(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var secondOpened atomic.Bool
	open := linuxfs.NewBoundary(node.Metadata).Child
	pool := newObservationPool(ctx, 2, func(fd int, name string) (linuxfs.Node, error) {
		if name == "b" {
			secondOpened.Store(true)
		}
		observed, err := open(fd, name)
		if name == "a" {
			cancel()
		}
		return observed, err
	})
	results := pool.observe(int(dir.Fd()), []string{"a", "b", "c", "d"}, nil)
	pool.close()
	firstOpen, secondErr := results[0].open, results[1].err
	for _, result := range results {
		pool.release(result)
	}
	if !firstOpen || secondOpened.Load() || !errors.Is(secondErr, context.Canceled) {
		t.Fatalf("first open = %v, second opened = %v, second error = %v", firstOpen, secondOpened.Load(), secondErr)
	}
	if len(pool.free) != len(pool.slots) || countDescriptors(t) > before {
		t.Fatal("cancelled range leaked slots or descriptors")
	}
}

func TestObservationRangeKeepsPerNameFailures(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d"} {
		dir := filepath.Join(root, name)
		must(t, os.Mkdir(dir, 0700))
		must(t, os.WriteFile(filepath.Join(dir, "leaf"), nil, 0600))
	}
	names := enumerationNames(t, root)
	ctx := t.Context()
	for _, tc := range []struct {
		name       string
		err        error
		wantMounts int
		peerOpens  int32
	}{
		{"mount skip", unix.EXDEV, 1, 1},
		{"descriptor replay", unix.EMFILE, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := countDescriptors(t)
			run := func(parallel bool) (*Session, int32) {
				node, err := linuxfs.Root(root)
				must(t, err)
				session := &Session{Index: store.New(0)}
				open := linuxfs.NewBoundary(node.Metadata).Child
				var failed atomic.Bool
				var peerOpens atomic.Int32
				observe := func(fd int, name string) (linuxfs.Node, error) {
					if name == names[1] {
						peerOpens.Add(1)
					}
					if name == names[0] && (tc.err == unix.EXDEV || parallel && failed.CompareAndSwap(false, true)) {
						return linuxfs.Node{}, tc.err
					}
					return open(fd, name)
				}
				w := walk{admission: newAdmission(session, nil), openChild: observe}
				if parallel {
					w.pool = newObservationPool(ctx, 2, observe)
					defer w.pool.close()
				}
				must(t, w.visit(ctx, 0, root, node, 0))
				w.admission.finalize()
				if tc.err == unix.EMFILE && parallel && (!failed.Load() || !w.pool.disabled) {
					t.Fatal("descriptor pressure did not trigger sequential replay")
				}
				return session, peerOpens.Load()
			}
			want, _ := run(false)
			got, peerOpens := run(true)
			assertSameScan(t, want, got)
			if got.SkippedMounts != tc.wantMounts || peerOpens != tc.peerOpens || countDescriptors(t) > before {
				t.Fatalf("got %d skipped mounts and %d opens of the paired name", got.SkippedMounts, peerOpens)
			}
		})
	}
}

func TestObservationDescriptorPressureReplaysSequentially(t *testing.T) {
	root := t.TempDir()
	for i := range 5 {
		dir := filepath.Join(root, fmt.Sprintf("d%d", i))
		must(t, os.Mkdir(dir, 0700))
		for _, name := range []string{"before", "pressure", "after"} {
			must(t, os.WriteFile(filepath.Join(dir, name), []byte("contents"), 0600))
		}
	}
	want, err := Run(t.Context(), root, Options{})
	must(t, err)
	before := countDescriptors(t)
	n, err := linuxfs.Root(root)
	must(t, err)
	ctx := t.Context()
	open := linuxfs.NewBoundary(n.Metadata).Child
	var failed atomic.Bool
	observe := func(fd int, name string) (linuxfs.Node, error) {
		if name == "pressure" && failed.CompareAndSwap(false, true) {
			return linuxfs.Node{}, unix.EMFILE
		}
		return open(fd, name)
	}
	got := &Session{Index: store.New(0)}
	w := walk{admission: newAdmission(got, nil), openChild: observe, pool: newObservationPool(ctx, 4, observe)}
	must(t, w.visit(ctx, 0, root, n, 0))
	w.admission.finalize()
	w.pool.close()
	if !failed.Load() || !w.pool.disabled || len(w.pool.free) != len(w.pool.slots) || countDescriptors(t) > before {
		t.Fatal("descriptor pressure did not discard the speculative window")
	}
	assertSameScan(t, want, got)
}

func TestParallelScanWithLowDescriptorLimit(t *testing.T) {
	const childRoot = "DISKANNER_TEST_LOW_FD_ROOT"
	if root := os.Getenv(childRoot); root != "" {
		var limit unix.Rlimit
		must(t, unix.Getrlimit(unix.RLIMIT_NOFILE, &limit))
		limit.Cur = min(limit.Cur, 24)
		must(t, unix.Setrlimit(unix.RLIMIT_NOFILE, &limit))
		if canObserveConcurrently(MaxWorkers) {
			t.Fatal("pool would consume the descriptor reserve")
		}
		before := countDescriptors(t)
		want, err := Run(t.Context(), root, Options{Workers: 1})
		must(t, err)
		got, err := Run(t.Context(), root, Options{Workers: MaxWorkers})
		must(t, err)
		entry, _ := got.Index.Entry(store.Root)
		if !entry.Partial || countDescriptors(t) > before {
			t.Fatal("expected partial coverage with all descriptors released")
		}
		assertSameScan(t, want, got)
		return
	}
	root := t.TempDir()
	path := root
	for range 48 {
		path = filepath.Join(path, "d")
		must(t, os.Mkdir(path, 0700))
		must(t, os.WriteFile(filepath.Join(path, "leaf"), nil, 0600))
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestParallelScanWithLowDescriptorLimit$")
	cmd.Env = append(os.Environ(), childRoot+"="+root)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("low-descriptor subprocess: %v\n%s", err, output)
	}
}
