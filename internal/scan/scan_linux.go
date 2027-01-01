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
	linkReservation    = 96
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
	*Session
	owners    analysis.Owners
	openChild func(int, string) (linuxfs.Node, error)
	live      *Live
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
	w := walk{Session: s, owners: make(analysis.Owners), openChild: linuxfs.NewBoundary(n.Metadata).Child, live: live}
	err = w.visit(ctx, 0, path, n, 0)
	live.begin()
	s.Index.Finalize()
	live.end()
	if err == nil {
		err = ctx.Err()
	}
	return s, err
}

func (w *walk) visit(ctx context.Context, parent store.ID, name string, n linuxfs.Node, depth int) error {
	id, err := w.accept(parent, name, n)
	if n.Kind != analysis.Directory || err != nil {
		n.Close()
		return err
	}
	if depth >= maxOpenDirectories {
		n.Close()
		w.report(id, store.DepthLimit)
		return nil
	}
	dir, err := n.Directory()
	n.Close()
	if err != nil {
		w.report(id, classify(err))
		return nil
	}
	defer dir.Close()
	if err := w.read(ctx, id, dir, depth); err != nil {
		w.live.begin()
		w.Index.MarkPartial(id)
		w.live.end()
		return err
	}
	return nil
}

func (w *walk) accept(parent store.ID, name string, n linuxfs.Node) (store.ID, error) {
	if w.live != nil {
		w.live.begin()
		defer w.live.end()
	}
	id, err := w.Index.Append(parent, name, n.Kind, n.Own)
	if err != nil || n.Kind == analysis.Directory || parent == 0 || n.Links <= 1 {
		return id, err
	}
	if _, ok := w.owners[n.Identity]; !ok && !w.Index.Reserve(linkReservation) {
		// The walk stops here, so no subsequent alias can be charged.
		w.Index.MarkPartial(id)
		return id, store.ErrLimit
	}
	if alias := w.owners.Attribute(n.Identity, id, w.Index.PathLess); alias != 0 {
		w.Index.Uncharge(alias)
	}
	return id, nil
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
				if err := w.placeholder(parent, name, classify(err)); err != nil {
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
				w.report(parent, classify(readErr))
			}
			return nil
		}
	}
}

func (w *walk) placeholder(parent store.ID, name string, issue store.Issue) error {
	w.live.begin()
	defer w.live.end()
	id, err := w.Index.AppendPlaceholder(parent, name, analysis.Sizes{Missing: analysis.MissingApparent | analysis.MissingAllocated})
	if err != nil {
		return err
	}
	w.issue(id, issue)
	return nil
}

func (w *walk) report(id store.ID, issue store.Issue) {
	w.live.begin()
	defer w.live.end()
	w.issue(id, issue)
}

func (w *walk) issue(id store.ID, i store.Issue) {
	w.Index.Report(id, i)
	if i == store.SkippedMount {
		w.SkippedMounts++
	} else {
		w.Issues++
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
