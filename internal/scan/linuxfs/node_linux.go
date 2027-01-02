// Package linuxfs provides pinned, read-only observations of Linux filesystem objects.
package linuxfs

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"

	"github.com/ffrangit/diskanner/internal/analysis"
	"golang.org/x/sys/unix"
)

var ErrMountUnknown = errors.New("cannot verify mount boundary")
var ErrIdentity = errors.New("filesystem identity unavailable")
var ErrRootSymlink = errors.New("scan root is a symbolic link; choose its destination explicitly")

type Metadata struct {
	Kind     analysis.Kind
	Own      analysis.Sizes
	Identity analysis.Identity
	Links    uint64
	Mount    uint64
	HasMount bool
}

type Node struct {
	fd int
	Metadata
}

const pathFlags = unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC

func Root(path string) (Node, error) {
	// A trailing slash would otherwise force resolution of the final symlink.
	requireDir := strings.HasSuffix(path, "/")
	if path != "" {
		path = strings.TrimRight(path, "/")
		if path == "" {
			path = "/"
		}
	}
	fd, err := unix.Open(path, pathFlags, 0)
	if err != nil {
		return Node{}, err
	}
	n, err := observe(fd)
	if err == nil && n.Kind == analysis.Symlink {
		n.Close()
		return Node{}, ErrRootSymlink
	}
	if err == nil && requireDir && n.Kind != analysis.Directory {
		n.Close()
		return Node{}, unix.ENOTDIR
	}
	return n, err
}

type Boundary struct {
	root          Metadata
	statxFallback atomic.Bool
}

func NewBoundary(root Metadata) *Boundary { return &Boundary{root: root} }

// Child takes one basename obtained from readdir. O_PATH never opens a device
// for I/O and O_NOFOLLOW pins a final symlink itself.
func (b *Boundary) Child(parent int, name string) (Node, error) {
	if !b.statxFallback.Load() {
		fd, err := unix.Openat2(parent, name, &unix.OpenHow{Flags: pathFlags, Resolve: unix.RESOLVE_NO_XDEV})
		if err == nil {
			return observe(fd)
		}
		if !b.enableStatxFallback(err) {
			return Node{}, err
		}
	}
	if !b.root.HasMount {
		return Node{}, ErrMountUnknown
	}
	fd, err := unix.Openat(parent, name, pathFlags, 0)
	if err != nil {
		return Node{}, err
	}
	n, err := observe(fd)
	if err != nil {
		return Node{}, err
	}
	if !n.HasMount || n.Mount != b.root.Mount {
		n.Close()
		if !n.HasMount {
			return Node{}, ErrMountUnknown
		}
		return Node{}, unix.EXDEV
	}
	return n, nil
}

func (b *Boundary) enableStatxFallback(err error) bool {
	if !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.EPERM) {
		return false
	}
	// In-flight openat2 calls still enforce RESOLVE_NO_XDEV. Later calls
	// use the pinned node's mount ID for the rest of this scan.
	b.statxFallback.Store(true)
	return true
}

func (n Node) Close() { _ = unix.Close(n.fd) }

// Directory opens the pinned directory, even if its old name was replaced.
func (n Node) Directory() (*os.File, error) {
	fd, err := unix.Openat(n.fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "scan directory"), nil
}

func observe(fd int) (Node, error) {
	m, err := metadata(fd)
	if err != nil {
		_ = unix.Close(fd)
		return Node{}, err
	}
	return Node{fd: fd, Metadata: m}, nil
}

func metadata(fd int) (Metadata, error) {
	var st unix.Statx_t
	err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS|unix.STATX_MNT_ID, &st)
	if err == nil {
		const identity = unix.STATX_TYPE | unix.STATX_INO | unix.STATX_NLINK
		if st.Mask&identity != identity {
			return Metadata{}, ErrIdentity
		}
		return Metadata{
			Kind: kind(uint32(st.Mode)), Own: analysis.FromStat(st.Size, st.Blocks, st.Mask&unix.STATX_SIZE != 0, st.Mask&unix.STATX_BLOCKS != 0),
			Identity: analysis.Identity{Device: unix.Mkdev(st.Dev_major, st.Dev_minor), Inode: st.Ino},
			Links:    uint64(st.Nlink), Mount: st.Mnt_id, HasMount: st.Mask&unix.STATX_MNT_ID != 0,
		}, nil
	}
	if !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.EPERM) {
		return Metadata{}, err
	}
	var s unix.Stat_t
	if err := unix.Fstat(fd, &s); err != nil {
		return Metadata{}, err
	}
	return Metadata{Kind: kind(uint32(s.Mode)), Own: analysis.FromStat(uint64(s.Size), uint64(s.Blocks), s.Size >= 0, s.Blocks >= 0),
		Identity: analysis.Identity{Device: uint64(s.Dev), Inode: uint64(s.Ino)}, Links: uint64(s.Nlink)}, nil
}

func kind(mode uint32) analysis.Kind {
	switch mode & unix.S_IFMT {
	case unix.S_IFREG:
		return analysis.File
	case unix.S_IFDIR:
		return analysis.Directory
	case unix.S_IFLNK:
		return analysis.Symlink
	default:
		return analysis.Special
	}
}
