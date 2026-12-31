// Package analysis defines filesystem-independent storage accounting rules.
package analysis

import "math"

type Kind uint8

const (
	Unknown Kind = iota
	File
	Directory
	Symlink
	Special
)

type Missing uint8

const (
	MissingAllocated Missing = 1 << iota
	MissingApparent
)

// Sizes holds observed bytes. Missing marks metrics with incomplete information.
type Sizes struct {
	Allocated, Apparent uint64
	Missing             Missing
}

func FromStat(size, blocks uint64, hasSize, hasBlocks bool) Sizes {
	var s Sizes
	if hasSize {
		s.Apparent = size
	} else {
		s.Missing |= MissingApparent
	}
	if hasBlocks && blocks <= math.MaxUint64/512 {
		s.Allocated = blocks * 512
	} else {
		s.Missing |= MissingAllocated
	}
	return s
}

func (s *Sizes) Add(v Sizes) {
	s.Missing |= v.Missing
	s.Allocated = s.addBytes(s.Allocated, v.Allocated, MissingAllocated)
	s.Apparent = s.addBytes(s.Apparent, v.Apparent, MissingApparent)
}

func (s *Sizes) addBytes(a, b uint64, bit Missing) uint64 {
	if math.MaxUint64-a < b {
		s.Missing |= bit
		return math.MaxUint64
	}
	return a + b
}

type Identity struct{ Device, Inode uint64 }

// Owners tracks only multiply linked non-directories. Path ordering uses raw
// bytes, independent of directory enumeration order or locale.
type Owners map[Identity]uint32

// Attribute keeps the entry whose full path sorts first, using the supplied comparison.
func (o Owners) Attribute(key Identity, id uint32, pathLess func(uint32, uint32) bool) (uncharged uint32) {
	previous, ok := o[key]
	if !ok {
		o[key] = id
		return 0
	}
	if pathLess(id, previous) {
		o[key] = id
		return previous
	}
	return id
}
