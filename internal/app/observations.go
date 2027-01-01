package app

import (
	"context"
	"slices"
	"unsafe"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/store"
)

const observationBlock = 1024

type observation struct {
	name             string
	total            analysis.Sizes
	id, parent       store.ID
	own              uint32 // 1-based offset for entries whose own bytes differ
	kind             analysis.Kind
	issue            store.Issue
	partial, charged bool
}

// observations stays in index ID order. A leaf-only append can share full
// blocks with the previous revision and copy at most one partial block.
type observations struct {
	blocks      []*[observationBlock]observation
	own         []analysis.Sizes
	len         uint32
	edits       uint64
	directories bool
	mixedSizes  bool
}

func (o *observations) at(i uint32) *observation {
	return &o.blocks[i/observationBlock][i%observationBlock]
}

func (o *observations) find(id store.ID) (uint32, bool) {
	lo, hi := uint32(0), o.len
	for lo < hi {
		mid := lo + (hi-lo)/2
		if o.at(mid).id < id {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, lo < o.len && o.at(lo).id == id
}

func (o *observations) append(id store.ID, e store.Entry) {
	if o.len%observationBlock == 0 {
		o.blocks = append(o.blocks, new([observationBlock]observation))
	}
	r := o.at(o.len)
	o.len++
	*r = observation{name: e.Name, total: e.Total, id: id, parent: e.Parent,
		kind: e.Kind, issue: e.Issue, partial: e.Partial, charged: e.Charged}
	if e.Own != e.Total {
		o.own = append(o.own, e.Own)
		r.own = uint32(len(o.own))
	}
	o.directories = o.directories || e.Kind == analysis.Directory
	allocated, ak := Allocated.Bytes(e.Total)
	apparent, pk := Apparent.Bytes(e.Total)
	o.mixedSizes = o.mixedSizes || ak != pk || ak && allocated != apparent
}

func captureChildren(ctx context.Context, index *store.Index, parent store.ID, prior *observations) (*observations, uint32) {
	out := &observations{edits: index.LiveEdits()}
	var shared uint32
	var after store.ID
	if prior != nil && !prior.directories && prior.edits == out.edits && prior.len != 0 {
		after = prior.at(prior.len - 1).id
		if index.NextChild(parent, after) == 0 {
			return prior, prior.len
		}
		*out, shared = *prior, prior.len
		out.blocks = slices.Clone(prior.blocks)
		out.own = slices.Clone(prior.own)
		if shared%observationBlock != 0 {
			last := *out.blocks[len(out.blocks)-1]
			out.blocks[len(out.blocks)-1] = &last
		}
	}
	for id := index.NextChild(parent, after); id != 0; id = index.NextChild(parent, id) {
		if out.len%256 == 0 && ctx.Err() != nil {
			break
		}
		e, _ := index.Entry(id)
		out.append(id, e)
	}
	return out, shared
}

func captureIssues(ctx context.Context, index *store.Index, count int) *observations {
	out := &observations{}
	if count != 0 {
		for i := 1; i <= index.Len(); i++ {
			if i%256 == 0 && ctx.Err() != nil {
				break
			}
			id := store.ID(i)
			e, _ := index.Entry(id)
			if e.Issue != store.OK {
				out.append(id, e)
			}
		}
	}
	return out
}

// QueryBytes estimates the storage held by one listing. Index-owned names,
// sort scratch space and Go runtime overhead are outside this estimate.
func (l *Listing) QueryBytes() uint64 {
	n := unsafe.Sizeof(*l) + unsafe.Sizeof(*l.raw) +
		uintptr(cap(l.Trail))*unsafe.Sizeof(Crumb{}) + uintptr(len(l.path)+len(l.view.search)) +
		uintptr(cap(l.raw.blocks))*unsafe.Sizeof((*[observationBlock]observation)(nil)) +
		uintptr(len(l.raw.blocks))*unsafe.Sizeof([observationBlock]observation{}) +
		uintptr(cap(l.raw.own))*unsafe.Sizeof(analysis.Sizes{})
	if l.prefix != nil {
		n += unsafe.Sizeof(*l.prefix)
	}
	if l.window != nil {
		n += unsafe.Sizeof(*l.window)
	}
	for i, o := range l.order {
		if i == 1 && len(o.rows) > 0 && len(l.order[0].rows) > 0 && &o.rows[0] == &l.order[0].rows[0] {
			continue
		}
		n += uintptr(cap(o.rows)+cap(o.ranks)) * unsafe.Sizeof(uint32(0))
	}
	return uint64(n)
}
