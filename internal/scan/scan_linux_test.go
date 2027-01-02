package scan

import (
	"context"
	"errors"
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan/linuxfs"
	"github.com/ffrangit/diskanner/internal/store"
	"golang.org/x/sys/unix"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestMinimumGoVersionForReaddirnames(t *testing.T) {
	// Check the declared floor even when the suite runs with a newer toolchain.
	// Earlier versions silently skip some valid Linux entries with d_ino == 0.
	module, err := os.ReadFile("../../go.mod")
	must(t, err)
	for line := range strings.Lines(string(module)) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "go" {
			if version.Compare("go"+fields[1], "go1.25.6") < 0 {
				t.Fatalf("minimum Go version %s precedes the Linux Readdirnames fix", fields[1])
			}
			return
		}
	}
	t.Fatal("go.mod has no Go version directive")
}

func fixture(t testing.TB) string {
	t.Helper()
	root := t.TempDir()
	p := func(name string) string { return filepath.Join(root, name) }
	for _, name := range []string{"z", "a", "empty"} {
		must(t, os.Mkdir(p(name), 0700))
	}
	must(t, os.WriteFile(p("z/payload"), []byte("diskanner"), 0600))
	must(t, os.Link(p("z/payload"), p("a/alias")))
	must(t, os.WriteFile(p("sparse"), nil, 0600))
	must(t, os.Truncate(p("sparse"), 1<<30))
	must(t, os.Symlink(".", p("loop")))
	must(t, os.Symlink("missing", p("broken")))
	must(t, unix.Mkfifo(p("fifo"), 0600))
	return root
}

func entries(t testing.TB, s *Session, root string) map[string]store.Entry {
	t.Helper()
	all := map[string]store.Entry{}
	for i := 1; i <= s.Index.Len(); i++ {
		id := store.ID(i)
		e, _ := s.Index.Entry(id)
		path, err := filepath.Rel(root, s.Index.Path(id))
		must(t, err)
		all[path] = e
	}
	return all
}

func TestFilesystemAccounting(t *testing.T) {
	root := fixture(t)
	s, err := Run(t.Context(), root, Options{})
	must(t, err)
	all := entries(t, s, root)
	if len(all) != 10 || all["."].Partial || s.Issues != 0 {
		t.Fatal(all)
	}
	owner, alias := all["a/alias"], all["z/payload"]
	if !owner.Charged || alias.Charged || owner.Own != alias.Own || alias.Total != (analysis.Sizes{}) {
		t.Fatal(owner, alias)
	}
	if all["loop"].Kind != analysis.Symlink || all["broken"].Own.Apparent != 7 || all["fifo"].Kind != analysis.Special {
		t.Fatal(all)
	}
	sparse := all["sparse"]
	if sparse.Own.Apparent != 1<<30 {
		t.Fatal(sparse)
	}
	var expected analysis.Sizes
	for path, e := range all {
		var st unix.Stat_t
		must(t, unix.Lstat(filepath.Join(root, path), &st))
		size := analysis.FromStat(uint64(st.Size), uint64(st.Blocks), true, true)
		if e.Own != size {
			t.Fatalf("%q: got %+v, want %+v", path, e.Own, size)
		}
		if path != "z/payload" {
			expected.Add(size)
		}
	}
	if all["."].Total != expected {
		t.Fatal(all["."], expected)
	}
	if all["a"].Total.Apparent != owner.Own.Apparent+all["a"].Own.Apparent || all["z"].Total != all["z"].Own {
		t.Fatal(all["a"], all["z"])
	}
}

func TestGNUDu(t *testing.T) {
	du, err := exec.LookPath("du")
	if err != nil {
		t.Skip("GNU du unavailable")
	}
	version, err := exec.Command(du, "--version").Output()
	if err != nil || !strings.Contains(string(version), "GNU coreutils") {
		t.Skip("requires GNU du")
	}
	root := fixture(t)
	s, err := Run(t.Context(), root, Options{})
	must(t, err)
	e, _ := s.Index.Entry(store.Root)
	measure := func(path string, flags ...string) uint64 {
		t.Helper()
		args := append([]string{"-sx", "-B1"}, flags...)
		out, err := exec.Command(du, append(args, "--", path)...).Output()
		must(t, err)
		n, err := strconv.ParseUint(strings.Fields(string(out))[0], 10, 64)
		must(t, err)
		return n
	}
	if allocated := measure(root); allocated != e.Total.Allocated {
		t.Fatalf("allocated: du %d, Diskanner %d", allocated, e.Total.Allocated)
	}
	// GNU du versions differ on directory st_size in apparent mode. Probe
	// an empty directory, then reconcile that policy using independent stat data.
	apparent := measure(root, "--apparent-size")
	if measure(filepath.Join(root, "empty"), "--apparent-size") == 0 {
		must(t, filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return err
			}
			info, err := entry.Info()
			if err == nil {
				apparent += uint64(info.Size())
			}
			return err
		}))
	}
	if apparent != e.Total.Apparent {
		t.Fatalf("adjusted du %d, Diskanner %d", apparent, e.Total.Apparent)
	}
}

func TestPermissionCoverage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged user")
	}
	root := t.TempDir()
	private := filepath.Join(root, "private")
	must(t, os.Mkdir(private, 0))
	t.Cleanup(func() { _ = os.Chmod(private, 0700) })
	must(t, os.WriteFile(filepath.Join(root, "public"), nil, 0600))
	s, err := Run(t.Context(), root, Options{})
	must(t, err)
	a := entries(t, s, root)
	if !a["."].Partial || a["private"].Issue != store.PermissionDenied || !a["public"].Charged || s.Issues != 1 {
		t.Fatal(a, s)
	}
	s, err = Run(t.Context(), private, Options{})
	must(t, err)
	e, _ := s.Index.Entry(store.Root)
	if !e.Partial || e.Issue != store.PermissionDenied {
		t.Fatal(e)
	}
}

func TestLimits(t *testing.T) {
	root := fixture(t)
	s, err := Run(t.Context(), root, Options{IndexBudget: 1})
	if !errors.Is(err, store.ErrLimit) || s.Index.Len() != 0 {
		t.Fatal(s, err)
	}
	probe := store.New(0)
	_, err = probe.Append(0, root, analysis.Directory, analysis.Sizes{})
	must(t, err)
	s, err = Run(t.Context(), root, Options{IndexBudget: probe.ReservedBytes()})
	e, _ := s.Index.Entry(store.Root)
	if !errors.Is(err, store.ErrLimit) || !e.Partial || e.Own != e.Total {
		t.Fatal(e, err)
	}
}

func TestSequentialAdmissionPrefix(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"z", "a", "raw-\xff"} {
		dir := filepath.Join(root, name)
		must(t, os.Mkdir(dir, 0700))
		must(t, os.WriteFile(filepath.Join(dir, "first"), []byte(name), 0600))
		must(t, os.WriteFile(filepath.Join(dir, "second"), nil, 0600))
	}

	want := []string{root}
	readNames := func(path string) []string {
		dir, err := os.Open(path)
		must(t, err)
		names, readErr := dir.Readdirnames(-1)
		must(t, dir.Close())
		must(t, readErr)
		return names
	}
	for _, directory := range readNames(root) {
		path := filepath.Join(root, directory)
		want = append(want, path)
		for _, file := range readNames(path) {
			want = append(want, filepath.Join(path, file))
		}
	}
	if len(want) != 10 {
		t.Fatalf("unexpected fixture order: %q", want)
	}
	check := func(s *Session, count int) {
		t.Helper()
		if s.Index.Len() != count || s.Issues != 0 || s.SkippedMounts != 0 {
			t.Fatalf("got %d entries, %d issues and %d skipped mounts", s.Index.Len(), s.Issues, s.SkippedMounts)
		}
		for i, path := range want[:count] {
			if got := s.Index.Path(store.ID(i + 1)); got != path {
				t.Fatalf("entry %d: got %q, want %q", i+1, got, path)
			}
		}
	}
	full, err := Run(t.Context(), root, Options{})
	must(t, err)
	check(full, len(want))
	rootEntry, _ := full.Index.Entry(store.Root)
	if rootEntry.Partial {
		t.Fatal("full traversal reported partial coverage")
	}
	// All ten records share one slab, and this fixture has no owner reservations.
	// Remove the name charges past the first file of the first branch.
	const retained = 3
	budget := full.Index.ReservedBytes()
	for _, path := range want[retained:] {
		budget -= uint64(len(filepath.Base(path)))
	}
	partial, err := Run(t.Context(), root, Options{IndexBudget: budget})
	if !errors.Is(err, store.ErrLimit) {
		t.Fatalf("got %v, want index limit", err)
	}
	check(partial, retained)
	rootEntry, _ = partial.Index.Entry(store.Root)
	branch, _ := partial.Index.Entry(store.Root + 1)
	file, _ := partial.Index.Entry(store.Root + 2)
	wantTotal := rootEntry.Own
	wantTotal.Add(branch.Own)
	wantTotal.Add(file.Own)
	if !rootEntry.Partial || !branch.Partial || file.Partial || rootEntry.Total != wantTotal {
		t.Fatalf("unexpected partial coverage or accounting: %+v, %+v, %+v", rootEntry, branch, file)
	}
}

func TestInterruptedTraversal(t *testing.T) {
	for _, scenario := range []string{"vanished", "cancel", "mount", "changed", "unverified"} {
		t.Run(scenario, func(t *testing.T) {
			path := fixture(t)
			before := countDescriptors(t)
			n, err := linuxfs.Root(path)
			must(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := &Session{Index: store.New(0)}
			b := linuxfs.NewBoundary(n.Metadata)
			w := walk{admission: newAdmission(s, nil), openChild: func(fd int, name string) (linuxfs.Node, error) {
				if name == "z" {
					switch scenario {
					case "vanished":
						return linuxfs.Node{}, unix.ENOENT
					case "changed":
						return linuxfs.Node{}, unix.ESTALE
					case "mount":
						return linuxfs.Node{}, unix.EXDEV
					case "unverified":
						return linuxfs.Node{}, linuxfs.ErrMountUnknown
					case "cancel":
						cancel()
					}
				}
				return b.Child(fd, name)
			}}
			err = w.visit(ctx, 0, path, n, 0)
			w.admission.finalize()
			if after := countDescriptors(t); after > before {
				t.Fatalf("open descriptors increased from %d to %d", before, after)
			}
			a := entries(t, s, path)
			if scenario == "cancel" {
				if !errors.Is(err, context.Canceled) || !a["."].Partial || !a["z"].Partial {
					t.Fatal(a, err)
				}
				return
			}
			must(t, err)
			issue := map[string]store.Issue{"vanished": store.Vanished, "changed": store.Changed, "mount": store.SkippedMount, "unverified": store.MountUnverified}[scenario]
			if a["z"].Issue != issue || a["z"].Charged || a["."].Partial != (scenario != "mount") || !a["a/alias"].Charged {
				t.Fatal(a)
			}
			if scenario == "mount" && (s.Issues != 0 || s.SkippedMounts != 1) {
				t.Fatal(s)
			}
		})
	}
}

func TestDepthLimit(t *testing.T) {
	root := t.TempDir()
	path := root
	for i := 0; i < maxOpenDirectories+1; i++ {
		path = filepath.Join(path, "d")
		must(t, os.Mkdir(path, 0700))
	}
	s, err := Run(t.Context(), root, Options{})
	must(t, err)
	last, _ := s.Index.Entry(store.ID(s.Index.Len()))
	if s.Issues != 1 || last.Issue != store.DepthLimit || s.Index.Len() != maxOpenDirectories+1 {
		t.Fatal(last, s)
	}
}

func TestFileRoot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	must(t, os.WriteFile(path, []byte("diskanner"), 0600))
	s, err := Run(t.Context(), path, Options{})
	must(t, err)
	e, _ := s.Index.Entry(store.Root)
	if e.Total.Apparent != 9 || e.Kind != analysis.File {
		t.Fatal(e)
	}
	if _, err := Run(t.Context(), path+"/", Options{}); !errors.Is(err, unix.ENOTDIR) {
		t.Fatal(err)
	}
	if _, err := Run(t.Context(), path+"-missing", Options{}); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Run(ctx, path, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDescriptorsReleased(t *testing.T) {
	root := fixture(t)
	index := store.New(0)
	_, err := index.Append(0, root, analysis.Directory, analysis.Sizes{})
	must(t, err)
	before := countDescriptors(t)
	for range 20 {
		_, err := Run(t.Context(), root, Options{})
		must(t, err)
		_, err = Run(t.Context(), root, Options{IndexBudget: index.ReservedBytes()})
		if !errors.Is(err, store.ErrLimit) {
			t.Fatalf("got %v, want index limit", err)
		}
	}
	if after := countDescriptors(t); after > before {
		t.Fatalf("open descriptors increased from %d to %d", before, after)
	}
}

func countDescriptors(t *testing.T) int {
	t.Helper()
	descriptors, err := os.ReadDir("/proc/self/fd")
	must(t, err)
	return len(descriptors)
}

func TestUnusualNamesAndSocket(t *testing.T) {
	root := t.TempDir()
	name := "bad\xff\x1b\n"
	must(t, os.WriteFile(filepath.Join(root, name), []byte("x"), 0600))
	// A socket inode is enough to exercise metadata-only observation.
	must(t, unix.Mknod(filepath.Join(root, "sock"), unix.S_IFSOCK|0600, 0))
	s, err := Run(t.Context(), root, Options{})
	must(t, err)
	e := entries(t, s, root)
	if e[name].Own.Apparent != 1 || e["sock"].Kind != analysis.Special || e["."].Partial {
		t.Fatal(e)
	}
}

func TestHardLinkBudget(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a")
	must(t, os.WriteFile(path, []byte("abc"), 0600))
	must(t, os.Link(path, filepath.Join(root, "b")))
	probe := store.New(0)
	_, err := probe.Append(0, root, analysis.Directory, analysis.Sizes{})
	must(t, err)
	s, err := Run(t.Context(), root, Options{IndexBudget: probe.ReservedBytes() + 1})
	e, _ := s.Index.Entry(store.Root)
	child, ok := s.Index.Entry(store.Root + 1)
	want := e.Own
	want.Add(child.Own)
	if !errors.Is(err, store.ErrLimit) || !e.Partial || !ok || !child.Partial || !child.Charged ||
		child.Own.Apparent != 3 || child.Total != child.Own || e.Total != want || s.Index.Len() != 2 {
		t.Fatal(s, e, child, err)
	}

	probe = store.New(0)
	_, err = probe.Append(0, path, analysis.File, analysis.Sizes{})
	must(t, err)
	s, err = Run(t.Context(), path, Options{IndexBudget: probe.ReservedBytes()})
	must(t, err)
	e, _ = s.Index.Entry(store.Root)
	if e.Partial || !e.Charged || e.Total != child.Own || s.Index.Len() != 1 {
		t.Fatal(s, e)
	}
}
