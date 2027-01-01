package tui

import (
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/app"
	"github.com/ffrangit/diskanner/internal/store"
)

var (
	up         = binding("↑ / k", "Move up", "up", "k")
	down       = binding("↓ / j", "Move down", "down", "j")
	parent     = binding("← / h", "Parent directory", "left", "h", "backspace")
	open       = binding("enter", "Open entry or breadcrumb", "enter", "right", "l")
	focusKey   = binding("tab", "Change focus", "tab", "shift+tab")
	back       = binding("esc", "Close view or input", "esc")
	find       = binding("/", "Search this directory", "/")
	sortKey    = binding("s", "Change sort order", "s")
	filterKey  = binding("f", "Change entry filter", "f")
	metricKey  = binding("m", "Switch allocated and apparent bytes", "m")
	issueKey   = binding("i", "Open issues and skipped mounts", "i")
	cancelKey  = binding("c", "Cancel the active scan", "c")
	newKey     = binding("r", "Start a new scan", "r")
	helpKey    = binding("? / F1", "Show help", "?", "f1")
	quitKey    = binding("q / Ctrl+Q", "Quit", "q", "ctrl+q")
	inspectKey = binding("v", "Open Inspector", "v")
	pageKey    = binding("pgup / pgdn", "Move by one page", "pgup", "pgdown")
	edgeKey    = binding("home / end", "First or last row", "home", "end")
)

func binding(hint, label string, keys ...string) key.Binding {
	return key.NewBinding(key.WithKeys(keys...), key.WithHelp(hint, label))
}

func (m *model) key(msg tea.KeyPressMsg) tea.Cmd {
	name := msg.String()
	switch name {
	case "ctrl+q":
		return m.quit()
	case "ctrl+c":
		if m.session.Running() {
			m.session.Cancel()
			return nil
		}
		return m.quit()
	case "f1":
		return m.toggleHelp()
	}
	if m.screen == newScan {
		return m.formKey(msg)
	}
	if m.screen == explorer && m.searching {
		switch name {
		case "enter":
			m.searching = false
			m.search.Blur()
			return nil
		case "esc":
			m.searching = false
			m.search.Blur()
			m.searches[m.nav.Directory] = m.oldSearch
			m.restoringSearch = true
			return m.invalidateList(false)
		default:
			return m.updateInput(msg)
		}
	}
	switch {
	case key.Matches(msg, quitKey):
		return m.quit()
	case key.Matches(msg, helpKey):
		return m.toggleHelp()
	case key.Matches(msg, newKey):
		return m.showForm()
	case key.Matches(msg, cancelKey):
		m.session.Cancel()
		return nil
	}

	switch m.screen {
	case help:
		if key.Matches(msg, back) {
			return m.toggleHelp()
		}
		m.helpOffset = m.scrollSecondary(m.helpOffset, name, len(m.helpLines()))
	case inspector:
		if key.Matches(msg, back, inspectKey, focusKey) {
			m.screen = m.inspectBack
			m.focus = rowsFocus
			return nil
		}
		m.inspectOffset = m.scrollSecondary(m.inspectOffset, name, len(m.inspectorLines(m.width)))
	case explorer, issues:
		return m.resultsKey(msg)
	}
	return nil
}

func (m *model) formKey(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		return m.begin()
	case "tab", "shift+tab":
		return m.changeFormFocus()
	case "esc":
		if m.session.Job != nil {
			m.path.Blur()
			m.screen = explorer
			return m.invalidateList(true)
		}
		m.path.Blur()
		m.scopeFocus = true
		return nil
	}
	if m.scopeFocus {
		switch msg.String() {
		case "left", "h":
			m.scope = (m.scope + app.ScopeCount - 1) % app.ScopeCount
		case "right", "l", "space", " ":
			m.scope = (m.scope + 1) % app.ScopeCount
		case "q":
			return m.quit()
		case "?":
			return m.toggleHelp()
		}
		return nil
	}
	return m.updateInput(msg)
}

func (m *model) changeFormFocus() tea.Cmd {
	m.scopeFocus = !m.scopeFocus
	if m.scopeFocus {
		m.path.Blur()
		return nil
	}
	return m.path.Focus()
}

func (m *model) showForm() tea.Cmd {
	if m.session.Job != nil {
		m.setPath(m.session.Job.Target.Path)
		m.scope = m.session.Job.Target.Scope
	}
	m.screen, m.scopeFocus, m.formError = newScan, false, ""
	m.finalPrior = nil
	m.searching = false
	m.restoringSearch = false
	m.pendingMetric = nil
	m.search.Blur()
	m.list, m.issuePath = nil, detailMsg{}
	return tea.Batch(m.invalidateList(true), m.path.Focus())
}

func (m *model) toggleHelp() tea.Cmd {
	if m.screen == help {
		m.screen = m.helpBack
		if m.screen == newScan && !m.scopeFocus {
			return m.path.Focus()
		}
		return nil
	}
	m.helpBack, m.screen, m.helpOffset = m.screen, help, 0
	return nil
}

func (m *model) resultsKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.restoringSearch && !key.Matches(msg, metricKey) {
		return nil
	}
	if key.Matches(msg, issueKey) || (m.screen == issues && key.Matches(msg, back)) {
		if m.screen == explorer {
			m.screen = issues
		} else {
			m.screen = explorer
		}
		m.focus = rowsFocus
		return m.invalidateList(true)
	}
	if key.Matches(msg, inspectKey) {
		return m.showInspector()
	}
	if key.Matches(msg, metricKey) {
		m.pendingRow = nil
		if m.pendingMetric != nil {
			m.pendingMetric = nil
			return m.refreshList(false)
		}
		next := (m.metric + 1) % 2
		if m.list != nil {
			list := m.list.WithMetric(next)
			if list.Available() < list.Len() {
				if _, ok := list.Position(m.selectedID()); !ok {
					m.pendingRow, m.pendingMetric = nil, &next
					return m.refreshList(false)
				}
			}
			m.list = list
			m.navigation().Restore(m.list, m.visibleRows())
		}
		m.metric = next
		if m.listCancel != nil {
			return m.refreshList(false)
		}
		return nil
	}
	if m.screen == explorer {
		switch {
		case key.Matches(msg, back):
			if m.focus != rowsFocus {
				m.focus = rowsFocus
				return nil
			}
			if m.searches[m.nav.Directory] != "" {
				delete(m.searches, m.nav.Directory)
				return m.invalidateList(false)
			}
		case key.Matches(msg, find):
			m.focus, m.searching = rowsFocus, true
			m.oldSearch = m.searches[m.nav.Directory]
			m.searchPosition = m.nav.Position()
			m.search.SetValue(m.oldSearch)
			m.search.CursorEnd()
			return m.search.Focus()
		case key.Matches(msg, sortKey):
			m.order = (m.order + 1) % app.OrderCount
			return m.invalidateList(false)
		case key.Matches(msg, filterKey):
			m.filter = (m.filter + 1) % app.FilterCount
			return m.invalidateList(false)
		}
	}
	if key.Matches(msg, focusKey) {
		return m.changeResultsFocus(msg.String() == "shift+tab")
	}
	if m.focus == trailFocus {
		return m.trailKey(msg)
	}
	if m.focus == inspectorFocus {
		if key.Matches(msg, open) {
			return m.showInspector()
		}
		return nil
	}
	if m.list == nil && m.finalPrior != nil {
		// The final observations have not arrived. Keep navigation intent
		// without applying it to the last provisional results.
		switch {
		case key.Matches(msg, open, parent):
			m.pendingOpen = &msg
		case key.Matches(msg, up, down, pageKey, edgeKey):
			m.rememberRow(msg, m.finalPrior.Len())
		}
		return nil
	}
	switch {
	case key.Matches(msg, open):
		return m.openSelected()
	case m.screen == explorer && key.Matches(msg, parent):
		if m.list != nil && len(m.list.Trail) > 1 {
			return m.openDirectory(m.list.Trail[len(m.list.Trail)-2].ID)
		}
	case key.Matches(msg, up, down, pageKey, edgeKey):
		if m.list != nil {
			current := m.navigation().Position().Cursor
			if m.pendingRow != nil {
				current = m.pendingRow.index
			}
			next := scrollOffset(current, msg.String(), m.visibleRows(), m.list.Len())
			return m.selectRow(next, navigationEdge(msg.String()))
		}
	}
	return nil
}

func (m *model) rememberRow(msg tea.KeyPressMsg, length int) {
	pos := m.navigation().Position()
	current := pos.Cursor
	if m.pendingRow != nil {
		current = m.pendingRow.index
	}
	next := scrollOffset(current, msg.String(), m.visibleRows(), length)
	m.pendingRow = &rowRequest{index: next, delta: next - pos.Cursor, anchor: pos.Selected, edge: navigationEdge(msg.String())}
}

func (m *model) changeResultsFocus(reverse bool) tea.Cmd {
	if m.screen == issues {
		return m.showInspector()
	}
	switch m.focus {
	case rowsFocus:
		if reverse && m.hasSidebar() {
			m.focus = inspectorFocus
		} else {
			m.focus = trailFocus
			if m.list != nil {
				m.crumb = max(0, len(m.list.Trail)-1)
			}
		}
	case trailFocus:
		if reverse {
			m.focus = rowsFocus
		} else if m.hasSidebar() {
			m.focus = inspectorFocus
		} else {
			return m.showInspector()
		}
	case inspectorFocus:
		if reverse {
			m.focus = trailFocus
		} else {
			m.focus = rowsFocus
		}
	}
	return nil
}

func (m *model) trailKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.list == nil || len(m.list.Trail) == 0 {
		return nil
	}
	switch msg.String() {
	case "left", "h":
		m.crumb = max(0, m.crumb-1)
	case "right", "l":
		m.crumb = min(m.crumb+1, len(m.list.Trail)-1)
	case "enter":
		return m.openDirectory(m.list.Trail[m.crumb].ID)
	}
	return nil
}

func (m *model) showInspector() tea.Cmd {
	if m.appliedVersion != m.listVersion || m.pendingRow != nil {
		return nil
	}
	m.inspectBack, m.screen, m.inspectOffset = m.screen, inspector, 0
	return m.requestDetail()
}

func (m *model) openSelected() tea.Cmd {
	if m.list == nil || m.appliedVersion != m.listVersion || m.pendingRow != nil {
		return nil
	}
	rows := m.list.Page(m.navigation().Position().Cursor, 1)
	if len(rows) == 0 {
		if m.screen == explorer && m.list.Entries != 0 {
			return m.showInspector()
		}
		return nil
	}
	row := rows[0]
	if m.screen == issues {
		m.screen, m.focus, m.filter = explorer, rowsFocus, app.All
		parentID := row.Parent
		if parentID == 0 {
			parentID = store.Root
		}
		delete(m.searches, parentID)
		m.nav.Jump(parentID, row.ID)
		return m.invalidateList(true)
	}
	if row.Kind == analysis.Directory {
		return m.openDirectory(row.ID)
	}
	return m.showInspector()
}

func (m *model) openDirectory(id store.ID) tea.Cmd {
	m.focus = rowsFocus
	if id == m.nav.Directory {
		return nil
	}
	m.nav.Open(id)
	return m.invalidateList(true)
}

func (m *model) selectRow(index int, edge rowEdge) tea.Cmd {
	// Existing page requests can absorb further movement. A replacement
	// search or filter clears that request and must publish its own rows first.
	if m.list == nil || m.appliedVersion != m.listVersion && m.pendingRow == nil {
		return nil
	}
	index = min(max(0, index), max(0, m.list.Len()-1))
	if !m.list.Covers(index) && m.list.Len() != 0 {
		pos := m.navigation().Position()
		req := &rowRequest{index: index, delta: index - pos.Cursor, anchor: pos.Selected, edge: edge}
		if m.pendingRow != nil && edge == noEdge && m.pendingRow.edge == noEdge {
			m.pendingRow = req
			return nil
		}
		m.pendingRow = req
		return m.refreshList(false)
	}
	hadPending := m.pendingRow != nil
	m.pendingRow = nil
	current := m.selectedID()
	m.navigation().Select(m.list, index, m.visibleRows())
	if hadPending && m.listCancel != nil {
		return m.refreshList(false)
	}
	if current != m.selectedID() {
		return m.requestDetail()
	}
	return nil
}

func navigationEdge(name string) rowEdge {
	switch name {
	case "home":
		return firstRow
	case "end":
		return lastRow
	default:
		return noEdge
	}
}

func scrollOffset(current int, name string, height, length int) int {
	switch name {
	case "up", "k":
		current--
	case "down", "j":
		current++
	case "pgup":
		current -= max(1, height)
	case "pgdown":
		current += max(1, height)
	case "home":
		current = 0
	case "end":
		current = length - 1
	}
	return min(max(0, current), max(0, length-1))
}

func (m *model) click(mouse tea.Mouse) tea.Cmd {
	if mouse.Button != tea.MouseLeft || m.screen != explorer && m.screen != issues || m.list == nil || m.searching || m.restoringSearch {
		return nil
	}
	if m.screen == explorer && mouse.Y == 2 && !m.searching {
		for _, segment := range m.crumbSegments() {
			if mouse.X >= segment.start && mouse.X < segment.end {
				return m.openDirectory(segment.id)
			}
		}
	}
	if mouse.Y < 6 || mouse.Y >= 6+m.visibleRows() {
		return nil
	}
	if m.appliedVersion != m.listVersion {
		return nil
	}
	if m.hasSidebar() && mouse.X >= m.tableWidth()+1 {
		m.focus = inspectorFocus
		return nil
	}
	m.focus = rowsFocus
	index := m.navigation().Position().Offset + mouse.Y - 6
	if m.list.Covers(index) {
		return m.selectRow(index, noEdge)
	}
	return nil
}

func (m *model) wheel(mouse tea.Mouse) tea.Cmd {
	var delta int
	switch mouse.Button {
	case tea.MouseWheelUp:
		delta = -3
	case tea.MouseWheelDown:
		delta = 3
	default:
		return nil
	}
	switch m.screen {
	case explorer, issues:
		if m.searching || m.restoringSearch {
			return nil
		}
		m.focus = rowsFocus
		return m.selectRow(m.navigation().Position().Cursor+delta, noEdge)
	case inspector:
		m.inspectOffset = m.scrollSecondary(m.inspectOffset+delta, "", len(m.inspectorLines(m.width)))
	case help:
		m.helpOffset = m.scrollSecondary(m.helpOffset+delta, "", len(m.helpLines()))
	}
	return nil
}

func (m *model) quit() tea.Cmd {
	m.close()
	return tea.Quit
}
