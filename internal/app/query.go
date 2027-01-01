package app

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

type Metric uint8

const (
	Allocated Metric = iota
	Apparent
)

func (m Metric) String() string {
	if m == Apparent {
		return "Apparent"
	}
	return "Allocated"
}

func (m Metric) Bytes(s analysis.Sizes) (uint64, bool) {
	if m == Apparent {
		return s.Apparent, s.Missing&analysis.MissingApparent == 0
	}
	return s.Allocated, s.Missing&analysis.MissingAllocated == 0
}

type Order uint8

const (
	Largest Order = iota
	Smallest
	Name
	OrderCount
)

func (o Order) String() string { return [...]string{"Largest first", "Smallest first", "Name"}[o] }

type Filter uint8

const (
	All Filter = iota
	Directories
	Files
	FilterCount
)

func (f Filter) String() string {
	return [...]string{"All entries", "Directories", "Non-directories"}[f]
}

type Query struct {
	Directory  store.ID
	Metric     Metric
	Order      Order
	Filter     Filter
	Search     string
	Issues     bool
	Since      uint64
	Refresh    bool
	Previous   *Listing
	Prefix     int      // Window target size; zero requests a complete listing.
	Anchor     store.ID // Keep this identity reachable in a bounded window.
	Delta      int      // Requested displacement from Anchor.
	Tail       bool     // Ask for the last window.
	PreferHead bool     // Keep incremental first-page updates when the anchor fits.
}

type Row struct {
	Name   string
	Bytes  uint64
	ID     store.ID
	Parent store.ID
	Kind   analysis.Kind
	Issue  store.Issue
	Known  bool
}

type Crumb struct {
	ID   store.ID
	Name string
}

type Listing struct {
	Revision      uint64
	Directory     store.ID
	Current, Root store.Entry
	Entries       int
	Issues        int
	Skipped       int
	IndexBytes    uint64
	IndexBudget   uint64
	Trail         []Crumb
	path          string

	source *listingSource
	view   listingKey
	metric Metric
	raw    *observations
	order  [2]ordering
	prefix *leadingRows
	window *rankWindow
}

type listingKey struct {
	order  Order
	filter Filter
	search string
	issues bool
}

// WithMetric switches between already ranked projections of the same revision.
func (l *Listing) WithMetric(metric Metric) *Listing {
	if l == nil || l.metric == metric {
		return l
	}
	next := *l
	next.metric = metric
	return &next
}

func (l *Listing) Len() int {
	if l.window != nil {
		return l.window.matches
	}
	if l.prefix != nil {
		return l.prefix.matches
	}
	return l.Available()
}

// Available is the number of ranks materialized for the active metric.
func (l *Listing) Available() int { return len(l.order[l.metric].rows) }
func (l *Listing) IsPrefix() bool { return l.prefix != nil && !l.prefix.tail }

// Bounds returns the half-open interval of available absolute ranks.
func (l *Listing) Bounds() (start, end int) {
	start = l.order[l.metric].start
	return start, start + l.Available()
}

func (l *Listing) Covers(rank int) bool {
	start, end := l.Bounds()
	return start <= rank && rank < end
}

func (l *Listing) At(offset int) (Row, bool) {
	rows := l.order[l.metric].rows
	offset -= l.order[l.metric].start
	if offset < 0 || offset >= len(rows) {
		return Row{}, false
	}
	r := l.raw.at(rows[offset])
	value, known := l.metric.Bytes(r.total)
	return Row{Name: r.name, Bytes: value, ID: r.id, Parent: r.parent, Kind: r.kind, Issue: r.issue,
		Known: known && r.kind != analysis.Unknown}, true
}

func (l *Listing) Page(offset, limit int) []Row {
	start, end := l.Bounds()
	if offset < start || offset >= end || limit <= 0 {
		return nil
	}
	page := make([]Row, min(limit, end-offset))
	for i := range page {
		page[i], _ = l.At(offset + i)
	}
	return page
}

func (l *Listing) Position(id store.ID) (int, bool) {
	o := l.order[l.metric]
	if o.ranks != nil {
		i, ok := l.raw.find(id)
		if !ok || o.ranks[i] == 0 {
			return 0, false
		}
		return int(o.ranks[i]) - 1, true
	}
	for i, offset := range o.rows {
		if l.raw.at(offset).id == id {
			return o.start + i, true
		}
	}
	return 0, false
}

type Detail struct {
	ID    store.ID
	Path  string
	Entry store.Entry
}

// Detail returns metadata from the same observation as the selected row.
// Issue paths live in other directories and are resolved separately by ID.
func (l *Listing) Detail(id store.ID) Detail {
	if id == l.Directory && l.Entries != 0 && l.Current.Kind != analysis.Unknown {
		return Detail{ID: id, Path: l.path, Entry: l.Current}
	}
	i, ok := l.raw.find(id)
	if !ok {
		return Detail{}
	}
	r := l.raw.at(i)
	d := Detail{ID: r.id, Entry: store.Entry{
		Name: r.name, Parent: r.parent, Kind: r.kind, Own: r.total, Total: r.total,
		Issue: r.issue, Partial: r.partial, Charged: r.charged,
	}}
	if r.own != 0 {
		d.Entry.Own = l.raw.own[r.own-1]
	}
	if !l.view.issues {
		d.Path = l.path
		if !strings.HasSuffix(d.Path, "/") {
			d.Path += "/"
		}
		d.Path += r.name
	}
	return d
}

// Path resolves an immutable name/parent chain within one scan generation.
func (j *Job) Path(ctx context.Context, id store.ID) (path string) {
	j.live.Read(func(s *scan.Session, _ uint64) {
		if ctx.Err() == nil {
			path = s.Index.Path(id)
		}
	})
	return path
}

// List publishes totals and a compact, immutable projection of one revision.
// Window selection uses a stable read. Full-list ranking runs outside the
// read lock. Both paths check cancellation between batches.
func (j *Job) List(ctx context.Context, query Query) *Listing {
	query.Prefix = min(max(0, query.Prefix), MaxWindowRows)
	if query.Prefix == 0 && (query.Anchor != 0 || query.Tail) {
		query.Prefix = MaxWindowRows
	}
	view := listingKey{order: query.Order, filter: query.Filter, search: strings.ToLower(query.Search), issues: query.Issues}
	previous := query.Previous
	if previous != nil && (previous.source != j.source || previous.Directory != query.Directory || previous.view.issues != view.issues) {
		previous = nil
		query.Refresh = true
	}
	if previous != nil && (previous.prefix != nil || previous.window != nil) &&
		(query.Prefix == 0 || previous.view != view) {
		previous = nil
		query.Refresh = true
	}
	if previous != nil && (previous.view != view || previous.metric != query.Metric) {
		query.Refresh = true
	}

	var result *Listing
	var shared uint32
	j.live.Read(func(s *scan.Session, revision uint64) {
		if ctx.Err() != nil || (!query.Refresh && query.Since == revision) {
			return
		}
		index := s.Index
		root, _ := index.Entry(store.Root)
		dir, _ := index.Entry(query.Directory)
		result = &Listing{
			Revision: revision, Directory: query.Directory, Current: dir, Root: root,
			Entries: index.Len(), Issues: s.Issues, Skipped: s.SkippedMounts,
			IndexBytes: index.ReservedBytes(), IndexBudget: index.Budget(), view: view, metric: query.Metric, source: j.source,
		}
		for id := query.Directory; id != 0; {
			entry, ok := index.Entry(id)
			if !ok {
				break
			}
			result.Trail = append(result.Trail, Crumb{ID: id, Name: entry.Name})
			id = entry.Parent
		}
		slices.Reverse(result.Trail)
		result.path = index.Path(query.Directory)
		switch {
		case query.Prefix > 0 && (previous != nil && (previous.prefix != nil || previous.window != nil) ||
			view.issues && s.Issues+s.SkippedMounts > MaxWindowRows || !view.issues && wide(index, query.Directory)):
			result.projectWindow(ctx, index, query, previous)
		case previous != nil && previous.Revision == revision:
			result.raw = previous.raw
			shared = result.raw.len
		case view.issues:
			result.raw = captureIssues(ctx, index, s.Issues+s.SkippedMounts)
		default:
			var prior *observations
			if previous != nil {
				prior = previous.raw
			}
			result.raw, shared = captureChildren(ctx, index, query.Directory, prior)
		}
	})
	if result == nil || ctx.Err() != nil {
		return nil
	}
	if result.prefix != nil || result.window != nil {
		return result
	}

	var before [2]ordering
	if previous != nil && previous.view == view {
		if previous.raw == result.raw {
			result.order = previous.order
			return result
		}
		if shared != 0 {
			before = previous.order
		}
	} else {
		shared = 0
	}
	result.order = rank(ctx, result.raw, view, before, shared)
	if ctx.Err() != nil {
		return nil
	}
	return result
}

// Match locally without allocating lowercase strings for every entry.
func containsFold(name, query string) bool {
	if query == "" {
		return true
	}
	for start := range name {
		rest := name[start:]
		matched := true
		for _, want := range query {
			got, size := utf8.DecodeRuneInString(rest)
			if size == 0 || unicode.ToLower(got) != want {
				matched = false
				break
			}
			rest = rest[size:]
		}
		if matched {
			return true
		}
	}
	return false
}

func compareRows(a, b *observation, view listingKey, metric Metric) int {
	if view.issues {
		return cmp.Compare(a.id, b.id)
	}
	if view.order != Name {
		av, ak := metric.Bytes(a.total)
		bv, bk := metric.Bytes(b.total)
		ak = ak && a.kind != analysis.Unknown
		bk = bk && b.kind != analysis.Unknown
		if ak != bk {
			if ak {
				return -1
			}
			return 1
		}
		if ak && av != bv {
			if view.order == Smallest {
				return cmp.Compare(av, bv)
			}
			return cmp.Compare(bv, av)
		}
	}
	if c := strings.Compare(a.name, b.name); c != 0 {
		return c
	}
	return cmp.Compare(a.id, b.id)
}
