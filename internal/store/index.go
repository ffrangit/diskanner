// Package store holds a single scan in memory. IDs are stable for the session.
package store

import (
	"errors"
	"math"
	"strings"
	"unsafe"

	"github.com/ffrangit/diskanner/internal/analysis"
)

type ID = uint32

const Root ID = 1
const chunkSize = 128
const DefaultBudget = 256 << 20

var ErrLimit = errors.New("session index memory limit reached")

type Issue uint8

const (
	OK Issue = iota
	SkippedMount
	PermissionDenied
	Vanished
	MountUnverified
	ReadError
	DepthLimit
	Changed
)

func (i Issue) String() string {
	return [...]string{"OK", "Skipped mount", "Permission denied", "Entry vanished", "Mount boundary unavailable", "Read error", "Directory depth limit reached", "Entry changed"}[i]
}

type Entry struct {
	Name              string
	Parent            ID
	Kind              analysis.Kind
	Own, Total        analysis.Sizes
	Issue             Issue
	Partial, Charged  bool
	first, last, next ID
}

type Index struct {
	chunks           []*[chunkSize]Entry
	length           ID
	budget, reserved uint64
	liveEdits        uint64
	finalized        bool
	live             bool
}

// NewLive maintains provisional rollups while a scan is in progress. The
// caller serializes mutations with reads and finalizes before handing it off.
func NewLive(budget uint64) *Index {
	s := New(budget)
	s.live = true
	return s
}

func New(budget uint64) *Index {
	if budget == 0 {
		budget = DefaultBudget
	}
	return &Index{budget: budget}
}

func (s *Index) Len() int              { return int(s.length) }
func (s *Index) ReservedBytes() uint64 { return s.reserved }
func (s *Index) Budget() uint64        { return s.budget }

// LiveEdits changes when an existing leaf's observation can change.
// Directory rollups may also change on append.
func (s *Index) LiveEdits() uint64 { return s.liveEdits }

// Reserve includes retained scan-side structures in the same logical budget.
func (s *Index) Reserve(n uint64) bool {
	if n > s.budget-s.reserved {
		return false
	}
	s.reserved += n
	return true
}

func (s *Index) Append(parent ID, name string, kind analysis.Kind, own analysis.Sizes) (ID, error) {
	return s.append(parent, name, kind, own, true)
}

func (s *Index) AppendPlaceholder(parent ID, name string, own analysis.Sizes) (ID, error) {
	return s.append(parent, name, analysis.Unknown, own, false)
}

func (s *Index) append(parent ID, name string, kind analysis.Kind, own analysis.Sizes, charged bool) (ID, error) {
	// Charge a whole slab before allocating it, plus room for its pointer.
	cost := uint64(len(name))
	newChunk := s.length%chunkSize == 0
	if newChunk {
		cost += uint64(unsafe.Sizeof([chunkSize]Entry{})) + 32
	}
	if s.length == math.MaxUint32 || !s.Reserve(cost) {
		return 0, ErrLimit
	}
	if newChunk {
		s.chunks = append(s.chunks, new([chunkSize]Entry))
	}
	s.length++
	id := s.length
	e := s.at(id)
	*e = Entry{Name: name, Parent: parent, Kind: kind, Own: own, Charged: charged}
	if parent != 0 {
		p := s.at(parent)
		if p.last != 0 {
			s.at(p.last).next = id
		} else {
			p.first = id
		}
		p.last = id
	}
	if s.live && charged {
		for current := id; current != 0; current = s.at(current).Parent {
			s.at(current).Total.Add(own)
		}
	}
	return id, nil
}

func (s *Index) at(id ID) *Entry { return &s.chunks[(id-1)/chunkSize][(id-1)%chunkSize] }

func (s *Index) Entry(id ID) (Entry, bool) {
	if id == 0 || id > s.length {
		return Entry{}, false
	}
	return *s.at(id), true
}

// Children returns a bounded page; pass its next cursor to resume.
func (s *Index) Children(parent, cursor ID, limit int) (page []ID, next ID) {
	if parent == 0 || parent > s.length || limit < 1 {
		return nil, 0
	}
	if cursor == 0 {
		cursor = s.at(parent).first
	}
	if cursor > s.length || (cursor != 0 && s.at(cursor).Parent != parent) {
		return nil, 0
	}
	for cursor != 0 && len(page) < limit {
		page = append(page, cursor)
		cursor = s.at(cursor).next
	}
	return page, cursor
}

// NextChild returns the child after a previously observed ID, or the first
// child if after is zero. Callers keep the index stable during a read.
func (s *Index) NextChild(parent, after ID) ID {
	if parent == 0 || parent > s.length {
		return 0
	}
	if after == 0 {
		return s.at(parent).first
	}
	if after <= s.length && s.at(after).Parent == parent {
		return s.at(after).next
	}
	return 0
}

// VisitChildren reads siblings in observation order. The callback must not
// modify or retain the entry pointer. The caller keeps the index stable.
func (s *Index) VisitChildren(parent, after ID, visit func(ID, *Entry) bool) {
	for id := s.NextChild(parent, after); id != 0; {
		entry := s.at(id)
		if !visit(id, entry) {
			return
		}
		id = entry.next
	}
}

// VisitEntries reads entries in observation order after the given ID.
// As with VisitChildren, the caller keeps the index stable, and the callback
// must not modify or retain the entry pointer.
func (s *Index) VisitEntries(after ID, visit func(ID, *Entry) bool) {
	for i := int(after) + 1; i <= s.Len(); i++ {
		id := ID(i)
		if !visit(id, s.at(id)) {
			return
		}
	}
}

func (s *Index) Path(id ID) string {
	if id == 0 || id > s.length {
		return ""
	}
	var parts []string
	for id != 0 {
		e := s.at(id)
		parts = append(parts, e.Name)
		id = e.Parent
	}
	var b strings.Builder
	for i := len(parts) - 1; i >= 0; i-- {
		if i < len(parts)-1 && !strings.HasSuffix(parts[i+1], "/") {
			b.WriteByte('/')
		}
		b.WriteString(parts[i])
	}
	return b.String()
}

// PathLess compares full paths in raw byte order for two indexed entries.
func (s *Index) PathLess(a, b ID) bool {
	left, right := s.at(a), s.at(b)
	if left.Parent == right.Parent {
		return left.Name < right.Name
	}
	return s.Path(a) < s.Path(b)
}

func (s *Index) Uncharge(id ID) {
	e := s.at(id)
	if s.live && e.Charged {
		s.liveEdits++
		for current := id; current != 0; current = s.at(current).Parent {
			total := &s.at(current).Total
			// Once a metric is unavailable, its exact value may be unknown
			// until finalization recalculates it from the current owners.
			if total.Missing&analysis.MissingAllocated == 0 {
				total.Allocated -= e.Own.Allocated
			}
			if total.Missing&analysis.MissingApparent == 0 {
				total.Apparent -= e.Own.Apparent
			}
		}
		if e.first == 0 {
			e.Total = analysis.Sizes{}
		}
	}
	e.Charged = false
}

func (s *Index) MarkPartial(id ID) {
	s.at(id).Partial = true
	if s.live {
		s.liveEdits++
		for parent := s.at(id).Parent; parent != 0 && !s.at(parent).Partial; parent = s.at(parent).Parent {
			s.at(parent).Partial = true
		}
	}
}

func (s *Index) Report(id ID, issue Issue) {
	s.at(id).Issue = issue
	if issue != SkippedMount {
		s.MarkPartial(id)
	} else if s.live {
		s.liveEdits++
	}
}

// Finalize rolls children into parents once after traversal, including on cancellation.
// Callers must complete all index mutations before finalizing.
func (s *Index) Finalize() {
	if s.finalized {
		return
	}
	s.finalized = true
	if s.live {
		// Rebuild directory aggregates. Leaf totals already match their
		// final charged contribution and need no projection invalidation.
		for id := s.length; id > 0; id-- {
			s.at(id).Total = analysis.Sizes{}
		}
	}
	for id := s.length; id > 0; id-- {
		e := s.at(id)
		if e.Charged {
			e.Total.Add(e.Own)
		}
		if e.Parent != 0 {
			p := s.at(e.Parent)
			p.Total.Add(e.Total)
			p.Partial = p.Partial || e.Partial
		}
	}
}
