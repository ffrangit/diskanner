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
	finalized        bool
}

func New(budget uint64) *Index {
	if budget == 0 {
		budget = DefaultBudget
	}
	return &Index{budget: budget}
}

func (s *Index) Len() int              { return int(s.length) }
func (s *Index) ReservedBytes() uint64 { return s.reserved }

// Reserve includes retained scan-side structures in the same logical budget.
func (s *Index) Reserve(n uint64) bool {
	if n > s.budget-s.reserved {
		return false
	}
	s.reserved += n
	return true
}

func (s *Index) Append(parent ID, name string, kind analysis.Kind, own analysis.Sizes) (ID, error) {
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
	*e = Entry{Name: name, Parent: parent, Kind: kind, Own: own, Charged: true}
	if parent != 0 {
		p := s.at(parent)
		if p.last != 0 {
			s.at(p.last).next = id
		} else {
			p.first = id
		}
		p.last = id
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

func (s *Index) Uncharge(id ID)    { s.at(id).Charged = false }
func (s *Index) MarkPartial(id ID) { s.at(id).Partial = true }
func (s *Index) Report(id ID, issue Issue) {
	e := s.at(id)
	e.Issue = issue
	if issue != SkippedMount {
		e.Partial = true
	}
}

// Finalize rolls children into parents once after traversal, including on cancellation.
// Callers must complete all index mutations before finalizing.
func (s *Index) Finalize() {
	if s.finalized {
		return
	}
	s.finalized = true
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
