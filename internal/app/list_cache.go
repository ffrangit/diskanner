package app

import (
	"slices"

	"github.com/ffrangit/diskanner/internal/store"
)

const (
	ListCacheBudget uint64 = 96 << 20
	listCacheLimit         = 8
)

// ListCache retains recent explorer projections. List validates their source,
// view and revision before exposing a new snapshot. Only the event loop uses
// the cache; query commands receive immutable copies of the selected pointers.
type ListCache struct {
	recent []*Listing
	bytes  uint64
}

func (c *ListCache) Get(id store.ID) *Listing {
	for i, list := range c.recent {
		if list.Directory == id {
			copy(c.recent[i:], c.recent[i+1:])
			c.recent[len(c.recent)-1] = list
			return list
		}
	}
	return nil
}

func (c *ListCache) Put(list *Listing) {
	if list == nil || list.view.issues {
		return
	}
	for i, old := range c.recent {
		if old.Directory == list.Directory {
			c.remove(i)
			break
		}
	}
	size := list.QueryBytes()
	if size > ListCacheBudget {
		return
	}
	for len(c.recent) == listCacheLimit || c.bytes+size > ListCacheBudget {
		c.remove(0)
	}
	c.recent = append(c.recent, list)
	c.bytes += size
}

func (c *ListCache) Bytes() uint64 { return c.bytes }

func (c *ListCache) remove(i int) {
	c.bytes -= c.recent[i].QueryBytes()
	c.recent = slices.Delete(c.recent, i, i+1)
}
