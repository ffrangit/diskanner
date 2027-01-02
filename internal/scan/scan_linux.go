// Package scan performs read-only Linux filesystem traversals.
package scan

import (
	"context"
	"errors"
	"fmt"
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
	MaxWorkers         = 16 // Maximum number of workers for one scan.
)

type Options struct {
	IndexBudget uint64
	RootKind    analysis.Kind // Unknown accepts any supported root kind.
	Workers     int           // Zero and one use sequential observation.
}

type Session struct {
	Index                 *store.Index
	Issues, SkippedMounts int
}

type walk struct {
	admission admission
	openChild func(int, string) (linuxfs.Node, error)
	pool      *observationPool
}

// Run returns a finalized session even on cancellation or a reached budget.
// An inaccessible root path can leave the index empty. Local failures are
// attached to entries and do not prevent scanning siblings.
func Run(ctx context.Context, path string, opts Options) (*Session, error) {
	return run(ctx, path, &Session{Index: store.New(opts.IndexBudget)}, nil, opts)
}

func run(ctx context.Context, path string, s *Session, live *Live, opts Options) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return s, err
	}
	if opts.Workers < 0 || opts.Workers > MaxWorkers {
		return s, fmt.Errorf("scan workers must be between 1 and %d", MaxWorkers)
	}
	n, err := linuxfs.Root(path)
	if err != nil {
		return s, &os.PathError{Op: "open root", Path: path, Err: err}
	}
	if opts.RootKind != analysis.Unknown && n.Kind != opts.RootKind {
		n.Close()
		return s, &os.PathError{Op: "open root", Path: path, Err: errors.New("path does not match the selected scan scope")}
	}
	w := walk{admission: newAdmission(s, live), openChild: linuxfs.NewBoundary(n.Metadata).Child}
	if opts.Workers > 1 && n.Kind == analysis.Directory && canObserveConcurrently(opts.Workers) {
		w.pool = newObservationPool(ctx, opts.Workers, w.openChild)
		defer w.pool.close()
	}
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
	if w.pool.recoverDescriptorPressure(err) {
		dir, err = n.Directory()
	}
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
		for len(names) > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(names) > 1 && w.pool.available() > 1 {
				used, err := w.readObserved(ctx, parent, fd, names, depth)
				if err != nil {
					return err
				}
				names = names[used:]
				continue
			}
			name := names[0]
			names = names[1:]
			n, err := w.openChild(fd, name)
			if w.pool.recoverDescriptorPressure(err) {
				n, err = w.openChild(fd, name)
			}
			if err := w.admitChild(ctx, parent, name, n, err, depth); err != nil {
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

func (w *walk) readObserved(ctx context.Context, parent store.ID, fd int, names []string, depth int) (int, error) {
	var backing [maxObservations]*observation
	results := w.pool.observe(fd, names, backing[:0])
	defer func() {
		for _, result := range results {
			if result != nil {
				w.pool.release(result)
			}
		}
	}()

	for i, result := range results {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		if w.pool.disabled {
			return i, nil // Continue with synchronous observations in DFS order.
		}
		n, err := result.node, result.err
		result.open = false // Transfer ownership to the traversal.
		w.pool.release(result)
		results[i] = nil
		if err := w.admitChild(ctx, parent, names[i], n, err, depth); err != nil {
			return i, err
		}
	}
	return len(results), nil
}

func (w *walk) admitChild(ctx context.Context, parent store.ID, name string, n linuxfs.Node, err error, depth int) error {
	if err != nil {
		return w.admission.placeholder(parent, name, classify(err))
	}
	return w.visit(ctx, parent, name, n, depth+1)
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
