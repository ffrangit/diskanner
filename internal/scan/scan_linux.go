// Package scan performs one sequential, read-only Linux filesystem traversal.
package scan

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan/linuxfs"
	"github.com/ffrangit/diskanner/internal/store"
	"golang.org/x/sys/unix"
)

const (
	batchSize          = 128
	maxOpenDirectories = 128
)

type Options struct {
	IndexBudget uint64
	RootKind    analysis.Kind // Unknown accepts any supported root kind.
}

type Session struct {
	Index                 *store.Index
	Issues, SkippedMounts int
}

type walk struct {
	admission admission
	openChild func(int, string) (linuxfs.Node, error)
}

// Run returns a finalized session even on cancellation or a reached budget.
// An inaccessible root path can leave the index empty. Local failures are
// attached to entries and do not prevent scanning siblings.
func Run(ctx context.Context, path string, opts Options) (*Session, error) {
	return run(ctx, path, &Session{Index: store.New(opts.IndexBudget)}, nil, opts.RootKind)
}

func run(ctx context.Context, path string, s *Session, live *Live, rootKind analysis.Kind) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return s, err
	}
	n, err := linuxfs.Root(path)
	if err != nil {
		return s, &os.PathError{Op: "open root", Path: path, Err: err}
	}
	if rootKind != analysis.Unknown && n.Kind != rootKind {
		n.Close()
		return s, &os.PathError{Op: "open root", Path: path, Err: errors.New("path does not match the selected scan scope")}
	}
	w := walk{admission: newAdmission(s, live), openChild: linuxfs.NewBoundary(n.Metadata).Child}
	err = w.visit(ctx, 0, path, n, 0)
	w.admission.finalize()
	if err == nil {
		err = ctx.Err()
	}
	return s, err
}

func (w *walk) visit(ctx context.Context, parent store.ID, name string, n linuxfs.Node, depth int) error {
	id, err := w.admission.accept(parent, name, n.Metadata)
	if n.Kind != analysis.Directory || err != nil {
		n.Close()
		return err
	}
	if depth >= maxOpenDirectories {
		n.Close()
		w.admission.report(id, store.DepthLimit)
		return nil
	}
	dir, err := n.Directory()
	n.Close()
	if err != nil {
		w.admission.report(id, classify(err))
		return nil
	}
	defer dir.Close()
	if err := w.read(ctx, id, dir, depth); err != nil {
		w.admission.markPartial(id)
		return err
	}
	return nil
}

func (w *walk) read(ctx context.Context, parent store.ID, dir *os.File, depth int) error {
	fd := int(dir.Fd())
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, readErr := dir.Readdirnames(batchSize)
		for _, name := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := w.openChild(fd, name)
			if err != nil {
				if err := w.admission.placeholder(parent, name, classify(err)); err != nil {
					return err
				}
				continue
			}
			if err := w.visit(ctx, parent, name, n, depth+1); err != nil {
				return err
			}
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				w.admission.report(parent, classify(readErr))
			}
			return nil
		}
	}
}

func classify(err error) store.Issue {
	switch {
	case errors.Is(err, unix.EXDEV):
		return store.SkippedMount
	case errors.Is(err, os.ErrPermission):
		return store.PermissionDenied
	case errors.Is(err, os.ErrNotExist):
		return store.Vanished
	case errors.Is(err, unix.ESTALE), errors.Is(err, unix.ENOTDIR):
		return store.Changed
	case errors.Is(err, linuxfs.ErrMountUnknown):
		return store.MountUnverified
	default:
		return store.ReadError
	}
}
