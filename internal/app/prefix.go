package app

import (
	"container/heap"
	"context"
	"slices"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/store"
)

// MaxWindowRows bounds the neighborhood requested by an interactive query.
const MaxWindowRows = 512

type leadingRows struct {
	last     store.ID
	matches  int
	limit    int
	edits    uint64
	hasDirs  bool
	distinct bool
	tail     bool
}

type candidate struct {
	row observation
	own analysis.Sizes
}

// The worst retained row is at the root. Most of a wide directory can be
// rejected by one comparison per distinct order, with O(limit) space.
type candidates struct {
	rows    []candidate
	view    listingKey
	metric  Metric
	reverse bool
}

func (c *candidates) Len() int { return len(c.rows) }
func (c *candidates) Less(i, j int) bool {
	return c.compare(&c.rows[i].row, &c.rows[j].row) > 0
}
func (c *candidates) Swap(i, j int) { c.rows[i], c.rows[j] = c.rows[j], c.rows[i] }
func (c *candidates) Push(x any)    { c.rows = append(c.rows, x.(candidate)) }
func (c *candidates) Pop() any {
	last := c.rows[len(c.rows)-1]
	c.rows = c.rows[:len(c.rows)-1]
	return last
}

func (c *candidates) compare(a, b *observation) int {
	if c.reverse {
		a, b = b, a
	}
	return compareRows(a, b, c.view, c.metric)
}

func (c *candidates) consider(row observation, own analysis.Sizes, limit int) {
	if limit == 0 {
		return
	}
	if len(c.rows) < limit {
		c.rows = append(c.rows, candidate{row, own})
		if len(c.rows) == limit {
			heap.Init(c)
		}
	} else if c.compare(&row, &c.rows[0].row) < 0 {
		c.rows[0] = candidate{row, own}
		heap.Fix(c, 0)
	}
}

func wide(index *store.Index, parent store.ID) bool {
	id := store.ID(0)
	for range MaxWindowRows {
		id = index.NextChild(parent, id)
		if id == 0 {
			return false
		}
	}
	return index.NextChild(parent, id) != 0
}

// leading computes the exact prefix, count and both metric orders in one
// stable read. A leaf-only append reuses the previous winners and scans only
// the suffix. Existing-entry edits and directory rollups force a fresh read.
func (l *Listing) leading(ctx context.Context, index *store.Index, limit int, previous *Listing) {
	l.edgeWindow(ctx, index, limit, false, previous)
}

func (l *Listing) edgeWindow(ctx context.Context, index *store.Index, limit int, tail bool, previous *Listing) {
	state := leadingRows{limit: limit, edits: index.LiveEdits(), tail: tail}
	orders := [2]candidates{
		{rows: make([]candidate, 0, limit), view: l.view, metric: Allocated, reverse: tail},
		{view: l.view, metric: Apparent, reverse: tail},
	}
	if previous != nil && previous.window == nil && previous.view == l.view &&
		!l.view.issues && (previous.prefix == nil && !tail ||
		previous.prefix != nil && previous.prefix.tail == tail && previous.prefix.limit >= limit) {
		prior := previous.prefix
		if prior == nil && previous.raw.len != 0 {
			prior = &leadingRows{
				last: previous.raw.at(previous.raw.len - 1).id, matches: previous.Len(),
				limit: limit, edits: previous.raw.edits, hasDirs: previous.raw.directories,
				distinct: previous.raw.mixedSizes && l.view.order != Name,
			}
		}
		if prior != nil && (previous.Revision == l.Revision || !prior.hasDirs && prior.edits == state.edits) {
			if previous.prefix != nil && index.NextChild(l.Directory, prior.last) == 0 {
				l.prefix, l.raw, l.order = prior, previous.raw, previous.order
				return
			}
			state = *prior
			for i := range orders {
				if i == 1 && !state.distinct {
					break
				}
				ranks := previous.order[i].rows
				for _, offset := range ranks[:min(len(ranks), state.limit)] {
					row := previous.raw.at(offset)
					own := row.total
					if row.own != 0 {
						own = previous.raw.own[row.own-1]
					}
					orders[i].consider(*row, own, state.limit)
				}
			}
		}
	}
	visited := 0
	l.visit(index, state.last, func(id store.ID, entry *store.Entry) bool {
		visited++
		if visited%256 == 0 && ctx.Err() != nil {
			return false
		}
		state.last = id
		dir := entry.Kind == analysis.Directory
		state.hasDirs = state.hasDirs || dir
		if !l.view.matches(entry) {
			return true
		}
		state.matches++
		row := observe(id, entry)
		if !state.distinct && !l.view.issues && l.view.order != Name && entry.Kind != analysis.Unknown {
			a, ak := Allocated.Bytes(entry.Total)
			p, pk := Apparent.Bytes(entry.Total)
			if ak != pk || ak && a != p {
				state.distinct = true
				orders[1].rows = slices.Clone(orders[0].rows)
			}
		}
		orders[0].consider(row, entry.Own, state.limit)
		if state.distinct {
			orders[1].consider(row, entry.Own, state.limit)
		}
		return true
	})
	if ctx.Err() != nil {
		return
	}
	var rows [2][]candidate
	var starts [2]int
	for i := range orders {
		c := &orders[i]
		if i == 1 && !state.distinct {
			rows[1], starts[1] = rows[0], starts[0]
			break
		}
		slices.SortFunc(c.rows, func(a, b candidate) int { return compareRows(&a.row, &b.row, l.view, c.metric) })
		rows[i] = c.rows
		if tail {
			starts[i] = state.matches - len(c.rows)
		}
	}
	l.prefix = &state
	l.publishWindow(rows, starts, state.edits)
}
