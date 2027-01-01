package tui

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ffrangit/diskanner/internal/analysis"
	"github.com/ffrangit/diskanner/internal/app"
	"github.com/ffrangit/diskanner/internal/store"
)

func (m *model) View() tea.View {
	var lines []string
	switch {
	case m.width < 26 || m.height < 11:
		lines = []string{m.brand(), "Enlarge the terminal", "Ctrl+Q quit"}
	default:
		switch m.screen {
		case newScan:
			lines = m.formView()
		case explorer, issues:
			lines = m.resultsView()
		case inspector:
			lines = m.secondaryView("Inspector", m.inspectorLines(m.width), m.inspectOffset, "Esc back   ↑/↓ scroll")
		case help:
			lines = m.secondaryView("Help", m.helpLines(), m.helpOffset, "Esc back   ↑/↓ scroll")
		}
	}
	for i := range lines {
		lines[i] = fit(lines[i], m.width)
	}
	view := tea.NewView(strings.Join(lines[:min(len(lines), m.height)], "\n"))
	view.AltScreen = true
	view.WindowTitle = "Diskanner"
	view.MouseMode = tea.MouseModeCellMotion
	view.ForegroundColor, view.BackgroundColor = m.styles.foreground, m.styles.background
	return view
}

func (m *model) brand() string { return m.styles.header.Render("Diskanner") }

func (m *model) status() string {
	status := m.session.Status
	switch status {
	case app.Complete:
		return m.styles.success.Render(string(status))
	case app.Partial, app.Cancelled, app.Cancelling:
		return m.styles.warning.Render(string(status))
	case app.Failed:
		return m.styles.failure.Render(string(status))
	default:
		return m.styles.accent.Render(string(status))
	}
}

func (m *model) top(label string) string {
	return align(m.brand()+"  "+m.styles.text.Render(label), m.status(), m.width)
}

func (m *model) formView() []string {
	pathMark, scopeMark := "›", " "
	if m.scopeFocus {
		pathMark, scopeMark = " ", "›"
	}
	lines := []string{
		m.top("New Scan"), "",
		m.styles.accent.Render(pathMark + " Path"), "  " + m.path.View(), "",
		m.styles.accent.Render(scopeMark+" Scope") + "  " + m.scope.String(),
		m.styles.muted.Render("  Stay on the selected path’s mount."),
	}
	if m.formError != "" {
		lines = append(lines, m.styles.failure.Render(m.formError))
	} else if m.escapedPath {
		lines = append(lines, m.styles.muted.Render("Escaped path · Ctrl+U clears"))
	}
	return m.withFooter(lines, "Enter scan   Tab focus   ←/→ scope", "F1 help  Ctrl+Q quit")
}

func (m *model) hasSidebar() bool { return m.width >= 100 && m.height >= 14 }

func (m *model) tableWidth() int {
	if m.hasSidebar() {
		return m.width - min(43, max(33, m.width/3)) - 1
	}
	return m.width
}

func (m *model) resultsView() []string {
	title := "Explorer"
	if m.screen == issues {
		title = "Issues"
	}
	path := ""
	if m.session.Job != nil {
		path = safe(m.session.Job.Target.Path)
	}
	lines := []string{
		m.top(title),
		m.styles.muted.Render("Root ") + fit(path, m.width-5),
		m.trailLine(),
		m.summaryLine(),
		m.summaryNote(),
	}
	width := m.tableWidth()
	heading := m.tableHeading(width)
	table := m.tableLines(width)
	if m.hasSidebar() {
		sideWidth := m.width - width - 1
		sideTitle := "Inspector"
		if m.focus == inspectorFocus {
			sideTitle = "› Inspector"
		}
		heading = pad(heading, width) + " " + m.styles.panel.Render(pad(" "+sideTitle, sideWidth))
		side := m.inspectorLines(sideWidth - 2)
		for i := range table {
			text := ""
			if i < len(side) {
				text = side[i]
			}
			table[i] = pad(table[i], width) + " " + m.styles.panel.Render(pad(" "+text, sideWidth))
		}
	}
	lines = append(lines, heading)
	lines = append(lines, table...)
	lines = append(lines, m.storageNotes()...)
	notice := m.resultsNotice()
	lines = append(lines, fit(notice, m.width))
	left, right := m.resultsActions()
	return m.withFooter(lines, left, right)
}

func (m *model) summaryLine() string {
	if m.list == nil || m.list.Entries == 0 {
		if m.session.Running() {
			return m.styles.muted.Render("Waiting for observed entries")
		}
		if m.list == nil && m.listCancel != nil {
			return m.styles.muted.Render("Loading observed totals")
		}
		return m.styles.muted.Render("No observed storage")
	}
	root := m.list.Root.Total
	return m.styles.muted.Render("Observed ") +
		m.styles.text.Render(number(app.Allocated, root, false)) + " allocated   " +
		m.styles.text.Render(number(app.Apparent, root, false)) + " apparent"
}

func (m *model) summaryNote() string {
	if m.list == nil || m.list.Entries == 0 {
		return ""
	}
	info := fmt.Sprintf("%d entries  ·  %d issues  ·  %d skipped mounts", m.list.Entries, m.list.Issues, m.list.Skipped)
	if len([]rune(info)) > m.width {
		info = fmt.Sprintf("%d ent · %d iss · %d mnt", m.list.Entries, m.list.Issues, m.list.Skipped)
		if len([]rune(info)) > m.width {
			info = fmt.Sprintf("E%d I%d M%d", m.list.Entries, m.list.Issues, m.list.Skipped)
		}
		return m.styles.muted.Render(info)
	}
	if m.list.Root.Partial && m.session.Running() {
		info += "  ·  partial coverage"
	}
	if m.width >= 88 && m.screen == explorer {
		dir, known := m.metric.Bytes(m.list.Current.Total)
		root, rootKnown := m.metric.Bytes(m.list.Root.Total)
		if known && rootKnown && root > 0 {
			return align(m.styles.muted.Render(info), m.ratio(dir, root, 10)+" of observed", m.width)
		}
	}
	return m.styles.muted.Render(info)
}

func (m *model) storageNotes() []string {
	var notes []string
	if m.list != nil {
		notes = append(notes, m.styles.muted.Render(fmt.Sprintf("Index %s / %s", human(m.list.IndexBytes), human(m.list.IndexBudget))))
	}
	if m.session.Err != nil {
		stop := safe(m.session.Err.Error())
		if errors.Is(m.session.Err, store.ErrLimit) && m.width < 36 {
			stop = "Index budget reached"
		}
		notes = append(notes, m.styles.warning.Render(stop))
	}
	return notes
}

func (m *model) tableHeading(width int) string {
	left := "  Name"
	if m.focus == rowsFocus {
		left = "› Name"
	}
	right := m.metric.String() + " contribution"
	if width < 55 {
		right = m.metric.String()
	} else if width >= 64 {
		right = "Observed share   " + right
	}
	if m.screen == issues {
		right = "Issue"
	}
	return m.styles.panel.Render(align(left, right+" ", width))
}

func (m *model) tableLines(width int) []string {
	limit := m.visibleRows()
	lines := make([]string, limit)
	nav := m.navigation().Position()
	rows := m.listRows(nav.Offset, limit)
	for i, row := range rows {
		lines[i] = m.renderRow(row, width, nav.Offset+i == nav.Cursor)
	}
	if len(rows) == 0 {
		lines[0] = "  " + m.styles.muted.Render(m.emptyMessage())
	}
	return lines
}

func (m *model) listRows(offset, limit int) []app.Row {
	if m.list == nil {
		return nil
	}
	return m.list.Page(offset, limit)
}

func (m *model) renderRow(row app.Row, width int, selected bool) string {
	mark := "  "
	if selected {
		mark = "› "
	}
	name := safe(row.Name)
	if row.Kind == analysis.Directory {
		name += "/"
	}
	size := "—"
	if row.Known {
		size = human(row.Bytes)
	}
	if m.screen == issues {
		size = fit(row.Issue.String(), max(10, width/2))
	} else if width >= 52 && row.Known {
		if total, ok := m.metric.Bytes(m.list.Current.Total); ok && total > 0 {
			barWidth := 0
			if m.width >= 100 {
				barWidth = 8
			}
			size = m.ratio(row.Bytes, total, barWidth) + "  " + size
		}
	}
	line := align(mark+name, size+" ", width)
	if selected {
		return m.styles.selection.Render(line)
	}
	return line
}

func (m *model) emptyMessage() string {
	switch {
	case m.list == nil && m.session.Status != app.Failed:
		return "Loading results…"
	case m.screen == issues:
		if m.session.Running() {
			return "No issues observed yet"
		}
		return "No issues or skipped mounts"
	case m.list == nil || m.list.Entries == 0:
		if m.session.Running() {
			return "Scanning this path…"
		}
		return "No entries observed"
	case m.list.Current.Kind != analysis.Directory:
		return "Single entry · Enter for details"
	case m.searches[m.nav.Directory] != "" || m.filter != app.All:
		return "No matching entries"
	case m.list.Current.Partial:
		return "No children observed · partial coverage"
	case m.session.Running():
		return "No entries observed in this directory yet"
	default:
		return "Empty directory"
	}
}

func (m *model) resultsNotice() string {
	if m.searching {
		return m.styles.accent.Render("Search ") + m.search.View()
	}
	if m.screen == issues {
		return m.styles.muted.Render("Enter locates the entry in Explorer")
	}
	part := "Sort: " + m.order.String() + "   Filter: " + m.filter.String()
	if m.list != nil && m.listVersion != m.appliedVersion {
		part = "Updating listing…"
	}
	if search := m.searches[m.nav.Directory]; search != "" {
		part += "   Search: " + safe(search)
	}
	if m.list != nil && m.list.Len() > 0 {
		return align(m.styles.muted.Render(part), fmt.Sprintf("%d/%d", m.nav.Position().Cursor+1, m.list.Len()), m.width)
	}
	return m.styles.muted.Render(part)
}

func (m *model) resultsActions() (string, string) {
	if m.searching {
		return "Enter apply  Esc restore", "Ctrl+Q quit"
	}
	if m.screen == issues {
		return "Enter locate  v inspect  Esc back", "? help  q quit"
	}
	left := "/ search  s sort  f filter  m metric  i issues  v inspect  r new"
	if m.width < 80 {
		left = "/ find  s sort  f filter  m metric  i issues"
	}
	if m.session.Running() {
		return left, "c cancel  ? help  q quit"
	}
	return left, "? help  q quit"
}

func (m *model) withFooter(lines []string, left, right string) []string {
	body := m.height - 1
	if len(lines) > body {
		lines = lines[:body]
	}
	for len(lines) < body {
		lines = append(lines, "")
	}
	return append(lines, m.styles.panel.Render(align(" "+left, right+" ", m.width)))
}

type crumbSegment struct {
	id         store.ID
	label      string
	start, end int
	active     bool
}

func (m *model) crumbSegments() []crumbSegment {
	if m.list == nil || len(m.list.Trail) == 0 || m.screen == issues {
		return nil
	}
	trail := m.list.Trail
	end := len(trail) - 1
	if m.focus == trailFocus {
		end = m.crumb
	}
	start := end
	budget := m.width - 5
	var spans []crumbSegment
	for i := end; i >= 0; i-- {
		label := fit(safe(trail[i].Name), min(25, max(1, budget)))
		cells := ansi.StringWidth(label)
		if cells == 0 || budget < cells {
			break
		}
		spans = append(spans, crumbSegment{id: trail[i].ID, label: label, active: m.focus == trailFocus && i == m.crumb})
		budget -= cells + 3
		start = i
	}
	x := 0
	if start > 0 {
		x = 4
	}
	for i := len(spans) - 1; i >= 0; i-- {
		spans[i].start = x
		spans[i].end = x + ansi.StringWidth(spans[i].label)
		x = spans[i].end + 3
	}
	return spans
}

func (m *model) trailLine() string {
	spans := m.crumbSegments()
	if len(spans) == 0 {
		return ""
	}
	var line strings.Builder
	if spans[len(spans)-1].start != 0 {
		line.WriteString(m.styles.muted.Render("… › "))
	}
	for i := len(spans) - 1; i >= 0; i-- {
		part := spans[i]
		if part.active {
			line.WriteString(m.styles.selection.Underline(true).Render(part.label))
		} else {
			line.WriteString(m.styles.accent.Render(part.label))
		}
		if i > 0 {
			line.WriteString(m.styles.muted.Render(" › "))
		}
	}
	return line.String()
}

func (m *model) secondaryView(title string, body []string, offset int, actions string) []string {
	limit := m.secondaryLimit()
	offset = m.scrollSecondary(offset, "", len(body))
	lines := []string{m.top(title), ""}
	lines = append(lines, body[offset:min(len(body), offset+limit)]...)
	return m.withFooter(lines, actions, "? help  q quit")
}

func (m *model) secondaryLimit() int { return max(1, m.height-4) }

func (m *model) scrollSecondary(offset int, key string, lines int) int {
	limit := m.secondaryLimit()
	return scrollOffset(offset, key, limit, max(0, lines-limit)+1)
}

func (m *model) inspectorLines(width int) []string {
	var detail app.Detail
	if m.list != nil {
		detail = m.list.Detail(m.selectedID())
	}
	if detail.ID == 0 {
		if m.session.Status == app.Failed {
			return []string{"No entry available"}
		}
		return []string{"Waiting for entry details"}
	}
	e := detail.Entry
	if detail.Path == "" && m.issuePath.id == detail.ID {
		detail.Path = m.issuePath.path
	}
	coverage := app.Complete
	switch {
	case e.Issue == store.SkippedMount:
		coverage = "Excluded mount"
	case e.Partial:
		coverage = app.Partial
	case m.session.Status == app.Cancelled:
		coverage = "Observed before cancellation"
	case m.session.Running():
		coverage = "Observing"
	case e.Kind == analysis.Directory && m.session.Status == app.Partial:
		coverage = "Observed · session partial"
	}
	lines := []string{
		m.styles.accent.Render(fit(safe(e.Name), width)),
		m.styles.muted.Render(kindName(e.Kind)),
		"",
		"Allocated  " + number(app.Allocated, e.Own, true),
		"Apparent   " + number(app.Apparent, e.Own, true),
		"",
		"Contribution",
		"  Allocated  " + number(app.Allocated, e.Total, true),
		"  Apparent   " + number(app.Apparent, e.Total, true),
		"",
		"Coverage  " + string(coverage),
	}
	if !e.Charged && e.Issue == store.OK {
		lines = append(lines, "Hard link · counted at another path")
	}
	if e.Issue != store.OK {
		lines = append(lines, m.styles.warning.Render(e.Issue.String()))
	}
	path := safe(detail.Path)
	if m.screen == inspector {
		lines = append(lines, "", "Path")
		lines = append(lines, strings.Split(ansi.Hardwrap(path, max(1, width-1), true), "\n")...)
	} else {
		lines = append(lines, "", m.styles.muted.Render(fit(path, width)))
	}
	return lines
}

func (m *model) helpBindings() []key.Binding {
	switch m.helpBack {
	case newScan:
		return []key.Binding{binding("enter", "Scan the chosen path on its mount"), focusKey,
			binding("← / →", "Change scope when it has focus"), back, binding("Ctrl+Q", "Quit")}
	case issues:
		return []key.Binding{up, down, pageKey, edgeKey, binding("enter", "Locate the issue in Explorer"), inspectKey, issueKey, back, cancelKey, newKey, quitKey}
	case inspector:
		return []key.Binding{up, down, pageKey, back, cancelKey, newKey, quitKey}
	default:
		return []key.Binding{up, down, pageKey, edgeKey, open, parent, focusKey, find, sortKey, filterKey,
			metricKey, issueKey, inspectKey, cancelKey, newKey, back, quitKey}
	}
}

func (m *model) helpLines() []string {
	binds := m.helpBindings()
	lines := make([]string, 0, len(binds)+3)
	for _, b := range binds {
		hint := b.Help()
		lines = append(lines, m.styles.accent.Render(pad(hint.Key, min(17, m.width/3)))+"  "+hint.Desc)
	}
	if m.helpBack == explorer || m.helpBack == issues {
		lines = append(lines, "", "Mouse  Select rows, scroll, or click a breadcrumb.", "Ctrl+C  Cancel an active scan or exit.")
	}
	return lines
}

func (m *model) ratio(value, denominator uint64, width int) string {
	share := min(1.0, float64(value)/float64(denominator))
	pct := fmt.Sprintf("%3.0f%%", share*100)
	if width == 0 {
		return pct
	}
	bars := int(share*float64(width) + 0.5)
	return m.styles.accent.Render(strings.Repeat("━", bars)) +
		m.styles.muted.Render(strings.Repeat("─", width-bars)) + " " + pct
}

func number(metric app.Metric, sizes analysis.Sizes, exact bool) string {
	bytes, known := metric.Bytes(sizes)
	if !known {
		return "Unavailable"
	}
	if exact {
		return fmt.Sprintf("%d B", bytes)
	}
	return human(bytes)
}

func human(bytes uint64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	}
	value := float64(bytes)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		value /= 1024
		if value < 1024 || unit == "EiB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return ""
}

func kindName(kind analysis.Kind) string {
	return [...]string{"Unobserved entry", "Regular file", "Directory", "Symbolic link", "Special entry"}[kind]
}
