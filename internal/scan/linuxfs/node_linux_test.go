package linuxfs

import (
	"errors"
	"os"
	"path/filepath"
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
		b := Boundary{root: n.Metadata, useStatx: fallback}
		if child, err := b.Child(n.fd, "proc"); !errors.Is(err, unix.EXDEV) {
			if err == nil {
				child.Close()
			}
			t.Fatal(fallback, err)
		}
	}
	b := Boundary{useStatx: true}
	if _, err := b.Child(n.fd, "proc"); !errors.Is(err, ErrMountUnknown) {
		t.Fatal(err)
	}
	// Force a different mount ID with the same underlying device.
	b = Boundary{useStatx: true, root: n.Metadata}
	b.root.Mount++
	if child, err := b.Child(n.fd, "."); !errors.Is(err, unix.EXDEV) {
		if err == nil {
			child.Close()
		}
		t.Fatal(err)
	}
	b.root = n.Metadata
	child, err := b.Child(n.fd, ".")
	if err != nil {
		t.Fatal(err)
	}
	child.Close()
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
		b := Boundary{root: root.Metadata, useStatx: fallback}
		child, err := b.Child(root.fd, "tmp")
		if err == nil {
			child.Close()
		}
		if !errors.Is(err, unix.EXDEV) {
			t.Fatalf("statx fallback %v: %v", fallback, err)
		}
	}
}
