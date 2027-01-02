package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/ffrangit/diskanner/internal/app"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

func TestNewScanKeyboard(t *testing.T) {
	m := newModel(t.Context(), "", scan.Options{}, "dark")
	m.Init()
	drive(m, press(m, tea.KeyEnter))
	requireView(t, m, "Enter a path")
	drive(m, press(m, tea.KeyTab))
	drive(m, press(m, tea.KeyRight))
	if !m.scopeFocus || m.scope != app.Directory {
		t.Fatal("scope focus or keyboard selection failed")
	}
	drive(m, press(m, tea.KeyF1))
	requireView(t, m, "Change scope")
	drive(m, press(m, tea.KeyEscape))
	drive(m, press(m, tea.KeyTab))
	path := t.TempDir()
	_, cmd := m.Update(tea.PasteMsg{Content: path})
	drive(m, cmd)
	if got := m.path.Value(); got != path {
		t.Fatalf("pasted path %q, want %q", got, path)
	}
	cmd = press(m, tea.KeyEnter)
	if cmd == nil || m.screen != explorer || m.session.Job.Target.Path != path {
		t.Fatal("Enter did not start the scan")
	}
	drive(m, press(m, 'c'))
	if m.session.Status != app.Cancelling {
		t.Fatal("keyboard cancellation did not reach the application")
	}
	drive(m, cmd)
	requireView(t, m, "Cancelled")
}

func TestExplorerInputAndPanels(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "nested")
	must(t, os.Mkdir(dir, 0700))
	must(t, os.WriteFile(filepath.Join(root, "raw\x1b\n"), []byte("abc"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, "inside"), []byte("abc"), 0600))
	m := scanFixture(t, root)
	m.Update(tea.WindowSizeMsg{Width: 124, Height: 25})
	requireView(t, m, "Inspector", "nested/", `raw\x1b\n`, "Allocated contribution")
	if strings.Contains(m.View().Content, "raw\x1b\n") {
		t.Fatal("raw control characters reached the view")
	}
	// Name order keeps the directory above the file regardless of allocated sizes.
	drive(m, press(m, 's'))
	drive(m, press(m, 's'))
	requireView(t, m, "Sort: Name")
	m.nav.Select(m.list, m.list.Len()-1, m.visibleRows())
	drive(m, press(m, 'k'))
	if row := m.list.Page(m.nav.Position().Cursor, 1)[0]; row.Name != "nested" {
		t.Fatal("Vim movement did not select the directory")
	}
	drive(m, press(m, 's'))
	drive(m, press(m, tea.KeyEnter))
	if m.nav.Directory == store.Root {
		t.Fatal("Enter did not open the directory")
	}
	requireView(t, m, "inside")
	drive(m, press(m, tea.KeyTab))
	if m.focus != trailFocus {
		t.Fatal("breadcrumb did not receive keyboard focus")
	}
	drive(m, press(m, tea.KeyLeft))
	drive(m, press(m, tea.KeyEnter))
	if m.nav.Directory != store.Root || m.list.Page(m.nav.Position().Cursor, 1)[0].Name != "nested" {
		t.Fatal("breadcrumb navigation lost selection")
	}
	drive(m, press(m, '/'))
	drive(m, press(m, 'z'))
	requireView(t, m, "No matching entries")
	drive(m, press(m, tea.KeyEscape))
	requireView(t, m, "nested/")
	drive(m, press(m, 's'))
	drive(m, press(m, 'f'))
	drive(m, press(m, 'm'))
	if m.order != app.Smallest || m.filter != app.Directories || m.metric != app.Apparent || m.list.Len() != 1 {
		t.Fatal("listing controls did not update")
	}
	drive(m, press(m, 'i'))
	requireView(t, m, "No issues or skipped mounts")
	drive(m, press(m, tea.KeyEscape))
	drive(m, press(m, 'v'))
	requireView(t, m, "Coverage", "Contribution")
	drive(m, press(m, tea.KeyEscape))
	if m.screen != explorer {
		t.Fatal("Inspector did not return to Explorer")
	}
}

func TestIssuesLocateEntry(t *testing.T) {
	root := t.TempDir()
	path := root
	for range 129 {
		path = filepath.Join(path, "d")
		must(t, os.Mkdir(path, 0700))
	}
	m := scanFixture(t, root)
	if m.session.Status != app.Partial {
		t.Fatal(m.session.Status)
	}
	drive(m, press(m, 'i'))
	requireView(t, m, "Directory depth limit")
	row := m.list.Page(0, 1)[0]
	drive(m, press(m, tea.KeyEnter))
	if m.screen != explorer || m.nav.Directory != row.Parent || m.nav.Position().Selected != row.ID {
		t.Fatal("Issue did not link to its indexed entry")
	}
}

func TestResizeEmptyAndColorProfiles(t *testing.T) {
	m := scanFixture(t, t.TempDir())
	for _, size := range [][2]int{{132, 31}, {88, 25}, {42, 14}, {9, 4}} {
		for _, profile := range []colorprofile.Profile{colorprofile.ASCII, colorprofile.ANSI, colorprofile.ANSI256, colorprofile.TrueColor} {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m.Update(tea.ColorProfileMsg{Profile: profile})
			for _, dark := range []bool{true, false} {
				m.dark = dark
				m.updateDesign()
				view := m.View()
				lines := strings.Split(view.Content, "\n")
				if len(lines) > size[1] || !view.AltScreen {
					t.Fatal("view exceeded terminal height")
				}
				for _, line := range lines {
					if ansi.StringWidth(line) > size[0] {
						t.Fatalf("line %q exceeds terminal width %d", ansi.Strip(line), size[0])
					}
				}
				if size[0] > 25 {
					requireView(t, m, "Empty directory", "Complete", "Observed")
				}
			}
		}
	}
}

func TestMouseAndStaleMessages(t *testing.T) {
	root := t.TempDir()
	must(t, os.Mkdir(filepath.Join(root, "nested"), 0700))
	m := scanFixture(t, root)
	drive(m, press(m, tea.KeyEnter))
	for _, crumb := range m.crumbSegments() {
		if crumb.id == store.Root {
			_, cmd := m.Update(tea.MouseClickMsg{X: crumb.start, Y: 2, Button: tea.MouseLeft})
			drive(m, cmd)
			break
		}
	}
	if m.nav.Directory != store.Root {
		t.Fatal("mouse click did not navigate breadcrumb")
	}
	list := m.list
	_, cmd := m.Update(listMsg{generation: m.session.Job.Generation + 1, version: m.listVersion, list: &app.Listing{Directory: 999}})
	drive(m, cmd)
	if m.list != list {
		t.Fatal("stale query replaced current results")
	}
}

func TestWindowedRendering(t *testing.T) {
	root := t.TempDir()
	for i := range 40 {
		must(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("entry-%02d", i)), nil, 0600))
	}
	m := scanFixture(t, root)
	m.Update(tea.WindowSizeMsg{Width: 51, Height: 14})
	drive(m, press(m, tea.KeyEnd))
	requireView(t, m, "entry-39", "40/40")
	text := ansi.Strip(m.View().Content)
	if strings.Contains(text, "entry-00") || m.nav.Position().Offset == 0 {
		t.Fatal("off-screen rows were rendered")
	}
	m.Update(tea.WindowSizeMsg{Width: 115, Height: 26})
	if row := m.list.Page(m.nav.Position().Cursor, 1)[0]; row.Name != "entry-39" {
		t.Fatal("resize changed the selected entry")
	}
}

func scanFixture(t *testing.T, path string) *model {
	t.Helper()
	m := newModel(t.Context(), path, scan.Options{}, "dark")
	m.screen = explorer
	job := m.session.Start(app.Target{Path: path})
	_, cmd := m.Update(job.Run())
	drive(m, cmd)
	return m
}

func press(m *model, code rune) tea.Cmd {
	msg := tea.KeyPressMsg{Code: code}
	if code >= 32 && code < 127 {
		msg.Text = string(code)
	}
	_, cmd := m.Update(msg)
	return cmd
}

func drive(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, sub := range msg {
			drive(m, sub)
		}
	case listMsg, detailMsg, app.Finished:
		_, next := m.Update(msg)
		drive(m, next)
	}
}

func requireView(t *testing.T, m *model, snippets ...string) {
	t.Helper()
	view := ansi.Strip(m.View().Content)
	for _, snippet := range snippets {
		if !strings.Contains(view, snippet) {
			t.Fatalf("missing %q in\n%s", snippet, view)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestEscapedPathFromPasteIsScannedExactly(t *testing.T) {
	for _, name := range []string{"before\nafter", "before�after"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, name)
			must(t, os.WriteFile(path, []byte("exact"), 0600))
			m := newModel(t.Context(), "", scan.Options{}, "dark")
			m.Init()
			_, cmd := m.Update(tea.PasteMsg{Content: path})
			drive(m, cmd)
			if !m.escapedPath || m.rawPath != path || strings.Contains(m.path.Value(), name) {
				t.Fatal("raw and displayed paths were not kept separately")
			}
			drive(m, press(m, tea.KeyEnter))
			if m.session.Job.Target.Path != path || m.list.Root.Own.Apparent != 5 {
				t.Fatal("scan used the displayed representation")
			}
		})
	}
}

func TestCancelledSearchKeepsSelectionAndScroll(t *testing.T) {
	root := t.TempDir()
	for i := range 50 {
		must(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("row-%02d", i)), nil, 0600))
	}
	m := scanFixture(t, root)
	drive(m, press(m, tea.KeyEnd))
	before := m.nav.Position()
	drive(m, press(m, '/'))
	drive(m, press(m, 'z'))
	requireView(t, m, "No matching entries")
	drive(m, press(m, tea.KeyEscape))
	if m.nav.Position() != before || before.Offset == 0 {
		t.Fatalf("got %+v, want %+v", m.nav.Position(), before)
	}
}

func TestFocusedBreadcrumbVisibleAtThirtyColumns(t *testing.T) {
	root := t.TempDir()
	must(t, os.Mkdir(filepath.Join(root, strings.Repeat("child", 16)), 0700))
	m := scanFixture(t, root)
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 17})
	drive(m, press(m, tea.KeyEnter))
	drive(m, press(m, tea.KeyTab))
	drive(m, press(m, tea.KeyLeft))
	for _, crumb := range m.crumbSegments() {
		if crumb.active && crumb.id == store.Root && crumb.end <= m.width {
			return
		}
	}
	t.Fatal("focused ancestor missing from the breadcrumb window")
}

func TestBudgetKeepsCountsAndStopReason(t *testing.T) {
	root := t.TempDir()
	for i := range 150 {
		must(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%03d", i)), nil, 0600))
	}
	m := newModel(t.Context(), root, scan.Options{IndexBudget: 13000}, "dark")
	m.screen = explorer
	job := m.session.Start(app.Target{Path: root})
	_, cmd := m.Update(job.Run())
	drive(m, cmd)
	if m.session.Status != app.Partial || m.list.IndexBudget != 13000 || m.list.IndexBytes > m.list.IndexBudget {
		t.Fatal("budget, state or accounting missing")
	}
	requireView(t, m, fmt.Sprintf("%d entries", m.list.Entries), "Index ", "session index memory limit reached")
}

func TestMetricSwitchUsesVisibleRevisionDuringPendingRefresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sparse")
	must(t, os.WriteFile(path, nil, 0600))
	must(t, os.Truncate(path, 1<<20))
	m := scanFixture(t, filepath.Dir(path))
	rev := m.list.Revision
	pending := m.requestList(true)
	if pending == nil {
		t.Fatal("no refresh pending")
	}
	if cmd := press(m, 'm'); cmd != nil {
		t.Fatal("metric switch started a new query")
	}
	row, ok := m.list.At(0)
	if !ok || row.Bytes != 1<<20 || m.list.Revision != rev {
		t.Fatal("metric switch did not populate the requested values")
	}
	drive(m, pending)
	requireView(t, m, "Apparent contribution", "1.0 MiB")
}

func TestSearchRestorePublishesOneCoherentView(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c-tail", "d-tail"} {
		must(t, os.Mkdir(filepath.Join(root, name), 0700))
	}
	m := scanFixture(t, root)
	m.order = app.Name
	drive(m, m.invalidateList(false))
	drive(m, press(m, 'j'))
	before := m.nav.Position()
	drive(m, press(m, '/'))
	for _, ch := range "tail" {
		drive(m, press(m, ch))
	}
	selected := m.selectedID()
	assertCoherent := func() {
		t.Helper()
		row, ok := m.list.At(m.nav.Position().Cursor)
		if !ok || row.ID != m.selectedID() || m.list.Detail(m.selectedID()).Entry.Name != row.Name {
			t.Fatal("table and Inspector selected different entries")
		}
	}
	pending := press(m, tea.KeyEscape)
	if pending == nil || m.selectedID() != selected {
		t.Fatal("the selected identity changed before the restored listing arrived")
	}
	assertCoherent()
	drive(m, press(m, tea.KeyEnter))
	if m.nav.Directory != store.Root {
		t.Fatal("Enter acted on a transitioning selection")
	}
	drive(m, press(m, 'm'))
	assertCoherent()
	drive(m, pending)
	assertCoherent()
	if m.nav.Position() != before || m.list.Detail(m.selectedID()).Entry.Name != "b" || m.metric != app.Apparent {
		t.Fatal("the restored frame lost its saved position or pending metric")
	}
}

func TestEnterUsesAppliedSearchOrFilter(t *testing.T) {
	for _, change := range []string{"search", "filter"} {
		t.Run(change, func(t *testing.T) {
			root := t.TempDir()
			must(t, os.Mkdir(filepath.Join(root, "a-other"), 0700))
			must(t, os.WriteFile(filepath.Join(root, "z-target"), nil, 0600))
			m := scanFixture(t, root)
			m.order = app.Name
			drive(m, m.invalidateList(false))
			if m.list.Detail(m.selectedID()).Entry.Name != "a-other" {
				t.Fatal("the old selection must be an excluded directory")
			}
			var pending tea.Cmd
			if change == "search" {
				drive(m, press(m, '/'))
				pending = press(m, 'z')
				drive(m, press(m, tea.KeyEnter))
			} else {
				drive(m, press(m, 'f')) // Directories
				pending = press(m, 'f') // Files
			}
			if pending == nil {
				t.Fatal("expected a replacement listing in flight")
			}
			if cmd := press(m, tea.KeyEnter); cmd != nil || m.nav.Directory != store.Root || m.screen != explorer {
				t.Fatal("Enter acted on the old listing")
			}
			if cmd := press(m, 'v'); cmd != nil || m.screen != explorer {
				t.Fatal("Inspector opened the old selection")
			}
			if cmd := press(m, 'j'); cmd != nil || m.list.Detail(m.selectedID()).Entry.Name != "a-other" {
				t.Fatal("navigation moved within the old listing")
			}
			drive(m, pending)
			drive(m, press(m, tea.KeyEnter))
			if m.screen != inspector || m.list.Detail(m.selectedID()).Entry.Name != "z-target" {
				t.Fatal("Enter did not open the selected file from the applied query")
			}
		})
	}
}

func TestGrowingViewportExpandsCenteredWindow(t *testing.T) {
	root := t.TempDir()
	for i := range 770 {
		path := filepath.Join(root, fmt.Sprintf("file-%04d", i))
		var data []byte
		if i == 525 {
			data = []byte("allocated")
		}
		must(t, os.WriteFile(path, data, 0600))
	}
	m := scanFixture(t, root)
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 28})
	drive(m, cmd)
	selected := m.selectedID()
	for range 3 {
		drive(m, press(m, 's'))
	}
	if m.list.IsPrefix() || m.list.Available() >= 83 || m.selectedID() != selected {
		t.Fatal("fixture did not produce the short centered window")
	}
	_, cmd = m.Update(tea.WindowSizeMsg{Width: 120, Height: 92})
	if cmd == nil {
		t.Fatal("growing beyond the retained window did not request coverage")
	}
	drive(m, cmd)
	rows := m.listRows(m.nav.Position().Offset, m.visibleRows())
	if len(rows) != 83 || rows[0].Name != "file-0525" || rows[82].Name != "file-0081" ||
		m.selectedID() != selected || m.list.Detail(selected).Entry.Name != "file-0525" ||
		m.list.Available() >= m.list.Len() {
		t.Fatalf("resized viewport should contain 83 ordered rows and keep its selection, got %d rows", len(rows))
	}
}

func TestCompactPartialResultsKeepAllCounts(t *testing.T) {
	root := t.TempDir()
	for i := range 150 {
		must(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("entry-%03d", i)), nil, 0600))
	}
	m := newModel(t.Context(), root, scan.Options{IndexBudget: 13000}, "dark")
	m.screen = explorer
	job := m.session.Start(app.Target{Path: root})
	_, cmd := m.Update(job.Run())
	drive(m, cmd)
	m.Update(tea.WindowSizeMsg{Width: 30, Height: 17})
	m.list.Issues, m.list.Skipped = 3, 2
	requireView(t, m, fmt.Sprintf("%d ent · 3 iss · 2 mnt", m.list.Entries), "Index ", "Index budget reached")
}

func TestWideDirectoryEndAndReturnPreserveIdentity(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "wide")
	must(t, os.Mkdir(child, 0700))
	for i := range 600 {
		must(t, os.WriteFile(filepath.Join(child, fmt.Sprintf("entry-%04d", i)), nil, 0600))
	}
	m := scanFixture(t, root)
	drive(m, press(m, tea.KeyEnter))
	if m.list.Available() >= m.list.Len() || m.list.Len() != 600 {
		t.Fatal("opening did not use an exact prefix")
	}
	drive(m, press(m, tea.KeyEnd))
	pos := m.nav.Position()
	if row, ok := m.list.At(pos.Cursor); !ok || pos.Cursor != 599 || row.Name != "entry-0599" {
		t.Fatal("End did not resolve the complete order")
	}
	drive(m, press(m, 'h'))
	drive(m, press(m, tea.KeyEnter))
	if m.nav.Position() != pos || m.list.Len() != 600 || m.list.Available() != 128 || !m.list.Covers(599) {
		t.Fatal("return did not preserve the exact tail projection and scroll position")
	}
	drive(m, press(m, tea.KeyHome))
	drive(m, m.requestList(true))
	row, ok := m.list.At(0)
	if !ok || row.Name != "entry-0000" || m.selectedID() != row.ID || m.list.Available() != 128 {
		t.Fatal("returning to the first page did not release the full ranking")
	}
}

func TestSelectionKeyDuringFinalizationUsesFinalListing(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b"} {
		must(t, os.WriteFile(filepath.Join(root, name), nil, 0600))
	}
	m := newModel(t.Context(), root, scan.Options{}, "dark")
	m.screen = explorer
	job := m.session.Start(app.Target{Path: root})
	finished := job.Run()
	drive(m, m.requestList(true))
	_, pending := m.Update(finished)
	if m.list != nil || pending == nil {
		t.Fatal("finalized observations must replace the visible list")
	}
	drive(m, press(m, 'j'))
	drive(m, pending)
	row, ok := m.list.At(m.nav.Position().Cursor)
	if !ok || row.Name != "b" || m.selectedID() != row.ID {
		t.Fatal("a navigation key during finalization was lost")
	}
}

func TestWindowsPreserveRanksAcrossPagingAndMetricChanges(t *testing.T) {
	root := t.TempDir()
	for i := range 750 {
		path := filepath.Join(root, fmt.Sprintf("file-%04d", i))
		must(t, os.WriteFile(path, nil, 0600))
		if i == 525 {
			must(t, os.Truncate(path, 2<<20))
		}
	}
	m := scanFixture(t, root)
	pageSize := m.visibleRows()
	kind := app.Allocated

	assertSelection := func(rank int, name string) {
		t.Helper()
		pos := m.nav.Position()
		selected, ok := m.list.At(pos.Cursor)
		if !ok || m.metric != kind || selected.Name != name || pos.Cursor != rank ||
			m.list.Detail(pos.Selected).Entry.Name != name || m.list.Available() >= m.list.Len() {
			t.Fatalf("wrong bounded selection at rank %d: position=%+v row=%+v", rank, pos, selected)
		}
	}
	// The sparse file starts at the front of the apparent order and is
	// outside the first allocated page. The identity must survive both ways.
	drive(m, press(m, 'm'))
	drive(m, press(m, tea.KeyHome))
	kind = app.Apparent
	assertSelection(0, "file-0525")
	drive(m, press(m, 'm'))
	kind = app.Allocated
	assertSelection(525, "file-0525")
	drive(m, press(m, 'm'))
	kind = app.Apparent
	assertSelection(0, "file-0525")
	drive(m, press(m, 'm'))
	kind = app.Allocated
	assertSelection(525, "file-0525")
	drive(m, press(m, tea.KeyEnd))
	assertSelection(749, "file-0749")
	for i := 1; i <= 12; i++ {
		drive(m, press(m, tea.KeyPgUp))
		rank := 749 - i*pageSize
		assertSelection(rank, fmt.Sprintf("file-%04d", rank))
	}
	for i := 11; i >= 0; i-- {
		drive(m, press(m, tea.KeyPgDown))
		rank := 749 - i*pageSize
		assertSelection(rank, fmt.Sprintf("file-%04d", rank))
	}
	drive(m, press(m, tea.KeyHome))
	assertSelection(0, "file-0000")
}

func TestPageKeysCoalesceAndHomeDiscardsPendingWindow(t *testing.T) {
	root := t.TempDir()
	for i := range 700 {
		must(t, os.WriteFile(filepath.Join(root, fmt.Sprintf("file-%04d", i)), nil, 0600))
	}
	m := scanFixture(t, root)
	m.nav.Select(m.list, 123, m.visibleRows())
	pending := press(m, tea.KeyPgDown)
	if pending == nil || m.nav.Position().Cursor != 123 {
		t.Fatal("an absent rank was published before the page arrived")
	}
	for range 22 {
		drive(m, press(m, tea.KeyPgDown))
	}
	drive(m, pending)
	if rank := m.nav.Position().Cursor; rank != 123+23*m.visibleRows() || m.list.Available() >= m.list.Len() {
		t.Fatalf("repeated page requests lost their exact target: %d", rank)
	}
	pending = press(m, tea.KeyEnd)
	if pending == nil {
		t.Fatal("expected last rank to require a query")
	}
	drive(m, press(m, tea.KeyHome))
	drive(m, pending)
	if row, ok := m.list.At(m.nav.Position().Cursor); !ok || row.Name != "file-0000" {
		t.Fatal("a stale tail response replaced the head")
	}
}
