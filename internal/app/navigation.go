package app

import "github.com/ffrangit/diskanner/internal/store"

type Position struct {
	Selected store.ID
	Cursor   int
	Offset   int
}

type Navigation struct {
	Directory store.ID
	Positions map[store.ID]Position
}

func NewNavigation() Navigation {
	return Navigation{Directory: store.Root, Positions: make(map[store.ID]Position)}
}

func (n *Navigation) Position() Position { return n.Positions[n.Directory] }

func (n *Navigation) Restore(list *Listing, height int) {
	pos := n.Position()
	if i, ok := list.Position(pos.Selected); ok {
		pos.Cursor = i
	}
	n.set(list, height, pos)
}

func (n *Navigation) Select(list *Listing, cursor, height int) {
	pos := n.Position()
	pos.Cursor = cursor
	n.set(list, height, pos)
}

func (n *Navigation) set(list *Listing, height int, pos Position) {
	if list == nil || list.Available() == 0 {
		n.Positions[n.Directory] = Position{}
		return
	}
	start, end := list.Bounds()
	pos.Cursor = min(max(pos.Cursor, start), end-1)
	height = max(height, 1)
	pos.Offset = min(max(pos.Offset, pos.Cursor-height+1, start), pos.Cursor, max(end-height, start))
	row, _ := list.At(pos.Cursor)
	pos.Selected = row.ID
	n.Positions[n.Directory] = pos
}

func (n *Navigation) Open(id store.ID) { n.Directory = id }

func (n *Navigation) Jump(parent, id store.ID) {
	n.Directory = parent
	n.Positions[parent] = Position{Selected: id}
}
