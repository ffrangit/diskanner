package analysis

import (
	"math"
	"testing"
)

func TestSizes(t *testing.T) {
	s := FromStat(1<<30, 8, true, true)
	if s.Apparent != 1<<30 || s.Allocated != 4096 || s.Missing != 0 {
		t.Fatal(s)
	}
	s.Add(FromStat(0, 0, true, false))
	if s.Allocated != 4096 || s.Missing != MissingAllocated {
		t.Fatal(s)
	}
	if zero := FromStat(0, 0, true, true); zero != (Sizes{}) {
		t.Fatal(zero)
	}
	if overflow := FromStat(0, math.MaxUint64, false, true); overflow.Missing != MissingAllocated|MissingApparent {
		t.Fatal(overflow)
	}
	s = Sizes{Apparent: math.MaxUint64, Allocated: math.MaxUint64}
	s.Add(Sizes{Apparent: 1, Allocated: 1})
	if s.Missing != MissingAllocated|MissingApparent || s.Apparent != math.MaxUint64 || s.Allocated != math.MaxUint64 {
		t.Fatal(s)
	}
}

func TestLinkAttribution(t *testing.T) {
	paths := []string{"", "/z", "/a/file", "/a-file", "/é", "/0"}
	pathLess := func(a, b uint32) bool { return paths[a] < paths[b] }
	for _, order := range [][]uint32{{1, 2, 3, 4}, {3, 4, 2, 1}} {
		owners := make(Owners)
		key := Identity{1, 42}
		charged := map[uint32]bool{}
		for _, id := range order {
			charged[id] = true
			alias := owners.Attribute(key, id, pathLess)
			delete(charged, alias)
		}
		if len(charged) != 1 || !charged[3] {
			t.Fatal(charged)
		}
		other := Identity{2, 42}
		if alias := owners.Attribute(other, 5, pathLess); alias != 0 {
			t.Fatal(alias)
		}
	}
}
