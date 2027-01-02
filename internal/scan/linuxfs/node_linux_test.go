package linuxfs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPinnedDirectory(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "old")
	if err := os.Mkdir(old, 0700); err != nil {
		t.Fatal(err)
	}
	n, err := Root(old)
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if err := os.Rename(old, filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", old); err != nil {
		t.Fatal(err)
	}
	d, err := n.Directory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	if err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	for _, p := range []string{old, old + "/"} {
		if _, err := Root(p); !errors.Is(err, ErrRootSymlink) {
			t.Fatal(err)
		}
	}
}

func TestMountBoundaries(t *testing.T) {
	n, err := Root("/")
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	p, err := Root("/proc")
	if err != nil {
		t.Skip(err)
	}
	defer p.Close()
	if !n.HasMount || !p.HasMount || n.Mount == p.Mount {
		t.Skip("requires a distinct proc mount with mount IDs")
	}
	for _, fallback := range []bool{false, true} {
		b := NewBoundary(n.Metadata)
		b.statxFallback.Store(fallback)
		if child, err := b.Child(n.fd, "proc"); !errors.Is(err, unix.EXDEV) {
			if err == nil {
				child.Close()
			}
			t.Fatal(fallback, err)
		}
	}
	b := NewBoundary(Metadata{})
	b.statxFallback.Store(true)
	if _, err := b.Child(n.fd, "proc"); !errors.Is(err, ErrMountUnknown) {
		t.Fatal(err)
	}
	// Force a different mount ID with the same underlying device.
	otherMount := n.Metadata
	otherMount.Mount++
	b = NewBoundary(otherMount)
	b.statxFallback.Store(true)
	if child, err := b.Child(n.fd, "."); !errors.Is(err, unix.EXDEV) {
		if err == nil {
			child.Close()
		}
		t.Fatal(err)
	}
	b = NewBoundary(n.Metadata)
	b.statxFallback.Store(true)
	child, err := b.Child(n.fd, ".")
	if err != nil {
		t.Fatal(err)
	}
	child.Close()
}

func TestMountFallbackErrors(t *testing.T) {
	for _, tc := range []struct {
		err      error
		fallback bool
	}{
		{unix.ENOSYS, true}, {unix.EINVAL, true}, {unix.EPERM, true},
		{unix.EXDEV, false}, {unix.ENOENT, false}, {unix.EACCES, false}, {unix.EMFILE, false},
	} {
		b := NewBoundary(Metadata{})
		if got := b.enableStatxFallback(tc.err); got != tc.fallback || b.statxFallback.Load() != tc.fallback {
			t.Errorf("fallback for %v: got %v, want %v", tc.err, got, tc.fallback)
		}
	}
}

func TestConcurrentMountFallbackReleasesDescriptors(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "child"), []byte("observed"), 0600); err != nil {
		t.Fatal(err)
	}
	n, err := Root(root)
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if !n.HasMount {
		t.Skip("requires a root with a statx mount ID")
	}

	b := NewBoundary(n.Metadata)
	otherMount := n.Metadata
	otherMount.Mount++
	rejected := NewBoundary(otherMount)
	rejected.enableStatxFallback(unix.ENOSYS)
	var group sync.WaitGroup
	start := make(chan struct{})
	for worker := range 8 {
		group.Go(func() {
			<-start
			for range 32 {
				if worker%2 == 0 && !b.enableStatxFallback(unix.ENOSYS) {
					t.Error("openat2 unavailability did not enable the fallback")
					return
				}
				child, err := b.Child(n.fd, "child")
				if err != nil {
					t.Error(err)
					return
				}
				child.Close()
				child, err = rejected.Child(n.fd, "child")
				if err == nil {
					child.Close()
				}
				if !errors.Is(err, unix.EXDEV) {
					t.Errorf("crossing: got %v, want EXDEV", err)
					return
				}
			}
		})
	}
	close(start)
	group.Wait()
	if !b.statxFallback.Load() {
		t.Fatal("fallback was not retained")
	}

	const fdRoot = "/proc/self/fd"
	descriptors, err := os.ReadDir(fdRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, descriptor := range descriptors {
		target, err := os.Readlink(filepath.Join(fdRoot, descriptor.Name()))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if strings.HasPrefix(target, root+"/") {
			t.Errorf("child descriptor %s still open for %q", descriptor.Name(), target)
		}
	}
}

// Sandboxes and some hosts expose /tmp as a bind mount of the root device.
// Exercise the actual kernel boundary without requiring mount privileges.
func TestRealSameDeviceMount(t *testing.T) {
	root, err := Root("/")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	tmp, err := Root("/tmp")
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	if !root.HasMount || !tmp.HasMount || root.Mount == tmp.Mount || root.Identity.Device != tmp.Identity.Device {
		t.Skip("requires /tmp on a separate mount of the root device")
	}
	for _, fallback := range []bool{false, true} {
		b := NewBoundary(root.Metadata)
		b.statxFallback.Store(fallback)
		child, err := b.Child(root.fd, "tmp")
		if err == nil {
			child.Close()
		}
		if !errors.Is(err, unix.EXDEV) {
			t.Fatalf("statx fallback %v: %v", fallback, err)
		}
	}
}
