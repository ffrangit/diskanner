package app

import (
	"cmp"
	"context"
	"slices"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/store"
)

type rankWindow struct {
	matches int
}

func (v listingKey) matches(e *store.Entry) bool {
	if v.issues {
		return e.Issue != store.OK
	}
	dir := e.Kind == analysis.Directory
	return !(v.filter == Directories && !dir || v.filter == Files && dir) && containsFold(e.Name, v.search)
}

func (l *Listing) visit(index *store.Index, after store.ID, visit func(store.ID, *store.Entry) bool) {
	if !l.view.issues {
		index.VisitChildren(l.Directory, after, visit)
		return
	}
	if l.Issues+l.Skipped == 0 {
		return
	}
	index.VisitEntries(after, visit)
}

func (l *Listing) projectWindow(ctx context.Context, index *store.Index, q Query, previous *Listing) {
	if q.Tail || q.Anchor == 0 {
		l.edgeWindow(ctx, index, q.Prefix, q.Tail, previous)
		return
	}
	if previous != nil && previous.view == l.view {
		if previous.Revision == l.Revision {
			list := previous.WithMetric(q.Metric)
			if rank, ok := list.Position(q.Anchor); ok && list.Covers(clampRank(rank+q.Delta, list.Len())) &&
				(previous.window != nil && list.Available() >= min(q.Prefix/2, list.Len()) ||
					previous.prefix != nil && previous.prefix.limit >= q.Prefix) {
				l.window, l.prefix, l.raw, l.order = previous.window, previous.prefix, previous.raw, previous.order
				return
			}
		}
	}
	entry, ok := index.Entry(q.Anchor)
	if !ok || !l.view.issues && entry.Parent != l.Directory || !l.view.matches(&entry) {
		l.leading(ctx, index, q.Prefix, previous)
		return
	}
	// Refreshing a visible head normally just extends its existing winners.
	// Keep the tail on an ordinary refresh while it still covers the anchor.
	// Explicit metric seeks and page moves go directly to the anchor.
	holdTail := previous != nil && previous.prefix != nil && previous.prefix.tail && previous.metric == q.Metric
	if (q.PreferHead || holdTail) && q.Delta == 0 {
		l.edgeWindow(ctx, index, q.Prefix, holdTail, previous)
		if _, ok := l.Position(q.Anchor); ok || ctx.Err() != nil {
			return
		}
		l.prefix = nil
	}
	l.centerWindow(ctx, index, q, entry, previous)
}

func clampRank(rank, count int) int { return min(max(0, rank), max(0, count-1)) }

func observe(id store.ID, entry *store.Entry) observation {
	return observation{name: entry.Name, id: id, parent: entry.Parent, total: entry.Total,
		kind: entry.Kind, issue: entry.Issue, partial: entry.Partial, charged: entry.Charged}
}

// Count rows strictly before the anchor to obtain its absolute rank. Keep
// only its nearest predecessors and successors using bounded heaps.
func (l *Listing) centerWindow(ctx context.Context, index *store.Index, q Query, anchor store.Entry, previous *Listing) {
	pivot := observe(q.Anchor, &anchor)
	// Leave room for the requested movement and the viewport after it.
	half := q.Prefix / 2
	left := min(q.Prefix, half+max(0, -q.Delta))
	right := min(q.Prefix, half+max(0, q.Delta))
	before := candidates{rows: make([]candidate, 0, left), view: l.view, metric: q.Metric, reverse: true}
	after := candidates{rows: make([]candidate, 0, right), view: l.view, metric: q.Metric}
	matches, rank, visited := 0, 0, 0
	l.visit(index, 0, func(id store.ID, entry *store.Entry) bool {
		visited++
		if visited%256 == 0 && ctx.Err() != nil {
			return false
		}
		if !l.view.matches(entry) {
			return true
		}
		matches++
		if id == q.Anchor {
			return true
		}
		row := observe(id, entry)
		if compareRows(&row, &pivot, l.view, q.Metric) < 0 {
			rank++
			before.consider(row, entry.Own, left)
		} else {
			after.consider(row, entry.Own, right)
		}
		return true
	})
	if ctx.Err() != nil {
		return
	}
	var rows [2][]candidate
	var starts [2]int
	centered := append(before.rows, candidate{pivot, anchor.Own})
	centered = append(centered, after.rows...)
	slices.SortFunc(centered, func(a, b candidate) int { return compareRows(&a.row, &b.row, l.view, q.Metric) })
	rows[q.Metric], starts[q.Metric] = centered, rank-len(before.rows)
	other := 1 - q.Metric
	if l.view.order == Name || l.view.issues {
		rows[other], starts[other] = rows[q.Metric], starts[q.Metric]
	} else if previous != nil && previous.Revision == l.Revision && previous.view == l.view &&
		(previous.prefix != nil || previous.window != nil) {
		// Keep the other exact window for a same-revision switch back.
		order := previous.order[other]
		starts[other] = order.start
		rows[other] = make([]candidate, 0, len(order.rows))
		for _, offset := range order.rows {
			row := previous.raw.at(offset)
			own := row.total
			if row.own != 0 {
				own = previous.raw.own[row.own-1]
			}
			rows[other] = append(rows[other], candidate{*row, own})
		}
	}
	l.window = &rankWindow{matches: matches}
	l.publishWindow(rows, starts, index.LiveEdits())
}

func (l *Listing) publishWindow(rows [2][]candidate, starts [2]int, edits uint64) {
	first, second := rows[0], rows[1]
	shared := len(first) > 0 && len(second) > 0 && &first[0] == &second[0]
	winners := slices.Clone(first)
	if !shared {
		winners = append(winners, second...)
	}
	slices.SortFunc(winners, func(a, b candidate) int { return cmp.Compare(a.row.id, b.row.id) })
	raw := &observations{edits: edits}
	for _, item := range winners {
		r := item.row
		if raw.len == 0 || raw.at(raw.len-1).id != r.id {
			raw.append(r.id, store.Entry{Name: r.name, Parent: r.parent, Total: r.total, Own: item.own,
				Kind: r.kind, Issue: r.issue, Partial: r.partial, Charged: r.charged})
		}
	}
	l.raw = raw
	for i, items := range rows {
		if i == 1 && shared {
			l.order[i] = l.order[0]
			continue
		}
		offsets := make([]uint32, 0, len(items))
		for _, item := range items {
			offset, _ := raw.find(item.row.id)
			offsets = append(offsets, offset)
		}
		l.order[i] = ordering{rows: offsets, start: starts[i]}
	}
}
