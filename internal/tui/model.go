// Package tui renders and coordinates Diskanner's interactive terminal interface.
package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/term"
	"github.com/ffrangit/diskanner/internal/app"
	"github.com/ffrangit/diskanner/internal/scan"
	"github.com/ffrangit/diskanner/internal/store"
)

type screen uint8

const (
	newScan screen = iota
	explorer
	issues
	inspector
	help
)

type focus uint8

const (
	rowsFocus focus = iota
	trailFocus
	inspectorFocus
)

const refreshInterval = 250 * time.Millisecond

type model struct {
	ctx                           context.Context
	session                       app.Session
	nav                           app.Navigation
	issueNav                      app.Navigation
	screen, helpBack, inspectBack screen
	focus                         focus
	crumb                         int

	width, height int
	dark          bool
	theme         string
	profile       colorprofile.Profile
	styles        design

	path, search    textinput.Model
	rawPath         string
	escapedPath     bool
	pathRejected    bool
	scope           app.Scope
	scopeFocus      bool
	formError       string
	searching       bool
	oldSearch       string
	searchPosition  app.Position
	restoringSearch bool
	searches        map[store.ID]string
	metric          app.Metric
	order           app.Order
	filter          app.Filter

	list           *app.Listing
	finalPrior     *app.Listing
	visited        app.ListCache
	pendingRow     *rowRequest
	pendingOpen    *tea.KeyPressMsg
	pendingMetric  *app.Metric
	listVersion    uint64
	appliedVersion uint64
	listCancel     context.CancelFunc
	listPending    bool
	issuePath      detailMsg
	detailVersion  uint64
	detailCancel   context.CancelFunc
	detailPending  bool
	helpOffset     int
	inspectOffset  int
}

type tickMsg uint64
type rowEdge uint8

const (
	noEdge rowEdge = iota
	firstRow
	lastRow
)

type rowRequest struct {
	index, delta int
	anchor       store.ID
	edge         rowEdge
}

func (r rowRequest) resolve(list *app.Listing) int {
	switch r.edge {
	case firstRow:
		return 0
	case lastRow:
		return list.Len() - 1
	}
	if rank, ok := list.Position(r.anchor); ok {
		return rank + r.delta
	}
	return r.index
}

type listMsg struct {
	generation, version uint64
	list                *app.Listing
}

type detailMsg struct {
	generation, version uint64
	id                  store.ID
	path                string
}

func Run(ctx context.Context, initial string, options scan.Options, in *os.File, out io.Writer) (err error) {
	file, ok := out.(*os.File)
	if !ok || !term.IsTerminal(in.Fd()) || !term.IsTerminal(file.Fd()) {
		return errors.New("interactive mode requires terminal input and output")
	}
	initialTTY, err := term.GetState(in.Fd())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, term.Restore(in.Fd(), initialTTY)) }()
	lifetime, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	output, err := openTerminalOutput(lifetime, file, cancel)
	if err != nil {
		return err
	}
	defer output.Close()
	m := newModel(lifetime, initial, options, os.Getenv("DISKANNER_THEME"))
	defer m.close()
	_, err = tea.NewProgram(m, tea.WithContext(lifetime), tea.WithInput(&pasteInput{File: in}),
		tea.WithFilter(terminalInputFilter),
		tea.WithOutput(output), tea.WithoutSignalHandler()).Run()
	if cause := context.Cause(lifetime); cause != nil && !errors.Is(err, cause) {
		err = errors.Join(err, cause)
	}
	return err
}

func newModel(ctx context.Context, initial string, options scan.Options, theme string) *model {
	m := &model{
		ctx: ctx, session: app.NewSession(ctx, options), nav: app.NewNavigation(), issueNav: app.NewNavigation(),
		width: 80, height: 24, theme: theme, dark: theme != "light",
		searches: make(map[store.ID]string), path: textinput.New(), search: textinput.New(),
	}
	m.path.Prompt, m.search.Prompt = "", ""
	// Let the terminal send pasted text directly, without a clipboard helper.
	m.path.KeyMap.Paste.SetEnabled(false)
	m.search.KeyMap.Paste.SetEnabled(false)
	m.path.Placeholder = "Enter a file or directory"
	m.search.Placeholder = "Filter this directory by name"
	m.setPath(initial)
	m.updateDesign()
	m.resize(m.width, m.height)
	return m
}

func (m *model) Init() tea.Cmd {
	blink := m.path.Focus()
	if m.theme == "light" || m.theme == "dark" {
		return blink
	}
	return tea.Batch(blink, tea.RequestBackgroundColor)
}

func (m *model) close() {
	m.session.Cancel()
	if m.listCancel != nil {
		m.listCancel()
	}
	if m.detailCancel != nil {
		m.detailCancel()
	}
}

func (m *model) setPath(path string) {
	m.rawPath, m.escapedPath, m.pathRejected = path, pathNeedsEscape(path), false
	if m.escapedPath {
		m.path.SetValue(asciiPath(path))
	} else {
		m.path.SetValue(path)
	}
	m.path.CursorEnd()
}

func (m *model) begin() tea.Cmd {
	if m.pathRejected {
		return nil
	}
	path := m.path.Value()
	if m.escapedPath {
		path = m.rawPath
	}
	if strings.ContainsRune(path, 0) {
		m.formError = "A path cannot contain a NUL byte."
		return nil
	}
	if path == "" {
		m.formError = "Enter a path to scan."
		return nil
	}
	m.formError = ""
	m.path.Blur()
	m.screen, m.focus = explorer, rowsFocus
	job := m.session.Start(app.Target{Path: path, Scope: m.scope})
	if job == nil {
		return nil
	}
	return m.beginJob(job)
}

func (m *model) beginJob(job *app.Job) tea.Cmd {
	m.nav, m.issueNav = app.NewNavigation(), app.NewNavigation()
	m.finalPrior = nil
	m.visited = app.ListCache{}
	m.pendingRow, m.pendingOpen, m.pendingMetric = nil, nil, nil
	m.searches = make(map[store.ID]string)
	m.issuePath = detailMsg{}
	m.crumb = 0
	m.searching = false
	m.restoringSearch = false
	m.search.Blur()
	m.screen, m.focus = explorer, rowsFocus
	return tea.Batch(func() tea.Msg { return job.Run() }, tick(job.Generation), m.invalidateList(true))
}

func tick(generation uint64) tea.Cmd {
	return tea.Tick(refreshInterval, func(time.Time) tea.Msg { return tickMsg(generation) })
}

func (m *model) baseScreen() screen {
	s := m.screen
	if s == help {
		s = m.helpBack
	}
	if s == inspector {
		s = m.inspectBack
	}
	return s
}

func (m *model) navigation() *app.Navigation {
	if m.baseScreen() == issues {
		return &m.issueNav
	}
	return &m.nav
}

func (m *model) selectedID() store.ID {
	id := m.navigation().Position().Selected
	if id == 0 {
		return m.nav.Directory
	}
	return id
}

func (m *model) invalidateList(clear bool) tea.Cmd {
	m.pendingRow, m.pendingOpen = nil, nil
	return m.refreshList(clear)
}

func (m *model) refreshList(clear bool) tea.Cmd {
	m.listVersion++
	if clear {
		m.list = nil
		m.issuePath = detailMsg{}
		if m.detailCancel != nil {
			m.detailCancel()
			m.detailVersion++
			m.detailPending = false
		}
	}
	if m.listCancel != nil {
		m.listCancel()
		m.listPending = true
		return nil
	}
	return m.requestList(true)
}

func (m *model) requestList(force bool) tea.Cmd {
	job := m.session.Job
	if job == nil || m.listCancel != nil || m.baseScreen() == newScan {
		return nil
	}
	query := app.Query{
		Directory: m.nav.Directory, Metric: m.metric, Order: m.order, Filter: m.filter,
		Search: m.searches[m.nav.Directory], Issues: m.baseScreen() == issues, Refresh: force, Previous: m.list,
	}
	if m.list != nil {
		query.Since = m.list.Revision
	} else if m.finalPrior != nil {
		query.Previous = m.finalPrior
	} else if !query.Issues {
		query.Previous = m.visited.Get(query.Directory)
	}
	query.Prefix = max(128, 2*m.visibleRows()+1)
	query.Anchor = m.navigation().Position().Selected
	query.PreferHead = m.pendingMetric == nil && m.pendingRow == nil &&
		(m.navigation().Position().Cursor+m.visibleRows() <= query.Prefix ||
			query.Previous != nil && query.Previous.IsPrefix())
	if m.restoringSearch && m.baseScreen() == explorer {
		query.Anchor = m.searchPosition.Selected
	}
	if m.pendingMetric != nil {
		query.Metric = *m.pendingMetric
	}
	if row := m.pendingRow; row != nil {
		switch row.edge {
		case firstRow:
			query.Anchor = 0
		case lastRow:
			query.Anchor, query.Tail = 0, true
		default:
			query.Anchor, query.Delta = row.anchor, row.delta
		}
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.listCancel = cancel
	version := m.listVersion
	return func() tea.Msg { return listMsg{job.Generation, version, job.List(ctx, query)} }
}

func (m *model) requestDetail() tea.Cmd {
	if m.session.Job == nil || m.baseScreen() != issues || m.list == nil {
		return nil
	}
	id := m.selectedID()
	if id == m.nav.Directory || m.issuePath.id == id && m.issuePath.generation == m.session.Job.Generation {
		return nil
	}
	if m.detailCancel != nil {
		m.detailCancel()
		m.detailVersion++
		m.detailPending = true
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.detailCancel = cancel
	m.detailVersion++
	version, job := m.detailVersion, m.session.Job
	return func() tea.Msg { return detailMsg{job.Generation, version, id, job.Path(ctx, id)} }
}

func (m *model) applyList(msg listMsg) tea.Cmd {
	if m.listCancel != nil {
		m.listCancel()
		m.listCancel = nil
	}
	if m.listPending {
		m.listPending = false
		return m.requestList(true)
	}
	if m.session.Job == nil || msg.generation != m.session.Job.Generation ||
		msg.version != m.listVersion || msg.list == nil || m.baseScreen() == newScan {
		return nil
	}
	metric := m.metric
	if m.pendingMetric != nil {
		metric = *m.pendingMetric
	}
	next := msg.list.WithMetric(metric)
	// Fast repeated page keys can request a rank beyond one window. Advance
	// the exact anchor without publishing an intermediate selection.
	if req := m.pendingRow; req != nil && next.Len() != 0 {
		wanted := min(max(0, req.resolve(next)), next.Len()-1)
		if !next.Covers(wanted) {
			start, end := next.Bounds()
			rank := min(max(start, wanted), end-1)
			if nearest, ok := next.At(rank); ok {
				req.anchor, req.delta, req.index = nearest.ID, wanted-rank, wanted
			}
			return m.requestList(true)
		}
	}
	m.list, m.metric, m.pendingMetric = next, metric, nil
	m.visited.Put(next)
	m.finalPrior = nil
	m.appliedVersion = msg.version
	m.crumb = min(m.crumb, max(len(m.list.Trail)-1, 0))
	if m.restoringSearch && m.baseScreen() == explorer {
		m.nav.Positions[m.nav.Directory] = m.searchPosition
		m.restoringSearch = false
	}
	m.navigation().Restore(m.list, m.visibleRows())
	if m.pendingRow != nil {
		m.navigation().Select(m.list, m.pendingRow.resolve(m.list), m.visibleRows())
		m.pendingRow = nil
	}
	if m.pendingOpen != nil {
		key := *m.pendingOpen
		m.pendingOpen = nil
		return m.resultsKey(key)
	}
	return m.requestDetail()
}

func (m *model) applyDetail(msg detailMsg) tea.Cmd {
	if m.detailCancel != nil {
		m.detailCancel()
		m.detailCancel = nil
	}
	if m.detailPending {
		m.detailPending = false
		return m.requestDetail()
	}
	if m.session.Job != nil && msg.generation == m.session.Job.Generation &&
		msg.version == m.detailVersion && msg.id == m.selectedID() && m.baseScreen() == issues {
		m.issuePath = msg
	}
	return nil
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch event := msg.(type) {
	case tea.WindowSizeMsg:
		height := m.visibleRows()
		m.resize(event.Width, event.Height)
		if m.list != nil {
			m.navigation().Restore(m.list, m.visibleRows())
		}
		if m.focus == inspectorFocus && !m.hasSidebar() {
			m.focus = rowsFocus
		}
		if rows := m.visibleRows(); rows > height &&
			(m.list != nil && m.list.Available() < min(rows, m.list.Len()) ||
				m.listCancel != nil && max(128, 2*height+1) < min(app.MaxWindowRows, 2*rows+1)) {
			return m, m.refreshList(false)
		}
	case tea.ColorProfileMsg:
		m.profile = event.Profile
		m.updateDesign()
	case tea.BackgroundColorMsg:
		if m.theme != "light" && m.theme != "dark" {
			m.dark = event.IsDark()
			m.updateDesign()
		}
	case app.Finished:
		if m.session.Job == nil || event.Generation != m.session.Job.Generation || !m.session.Running() {
			return m, nil
		}
		if replacement := m.session.Finish(event); replacement != nil {
			return m, m.beginJob(replacement)
		}
		// Only show finalized observations under the completed scan status.
		m.finalPrior = m.list
		return m, m.refreshList(true)
	case tickMsg:
		if m.session.Job != nil && uint64(event) == m.session.Job.Generation && m.session.Running() {
			return m, tea.Batch(m.requestList(false), tick(uint64(event)))
		}
	case listMsg:
		return m, m.applyList(event)
	case detailMsg:
		return m, m.applyDetail(event)
	case tea.KeyPressMsg:
		return m, m.key(event)
	case tea.MouseClickMsg:
		return m, m.click(event.Mouse())
	case tea.MouseWheelMsg:
		return m, m.wheel(event.Mouse())
	default:
		return m, m.updateInput(msg)
	}
	return m, nil
}

func (m *model) resize(width, height int) {
	m.width, m.height = max(1, width), max(1, height)
	m.path.SetWidth(max(1, m.width-8))
	m.search.SetWidth(max(1, m.width-10))
}

func (m *model) visibleRows() int {
	return max(1, m.height-8-len(m.storageNotes()))
}

func (m *model) updateInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch {
	case m.screen == newScan && !m.scopeFocus:
		return m.updatePath(msg)
	case m.screen == explorer && m.searching:
		before := m.search.Value()
		m.search, cmd = m.search.Update(msg)
		if m.search.Value() != before {
			m.searches[m.nav.Directory] = m.search.Value()
			return tea.Batch(cmd, m.invalidateList(false))
		}
	}
	return cmd
}

// updatePath keeps an exact raw value if the text editor would alter inserted
// bytes. The escaped representation can be cleared before editing a new path.
func (m *model) updatePath(msg tea.Msg) tea.Cmd {
	var input string
	switch event := msg.(type) {
	case tea.KeyPressMsg:
		if event.String() == "ctrl+u" && (m.escapedPath || m.pathRejected) {
			m.formError = ""
			m.setPath("")
			return nil
		}
		input = event.Text
	case tea.PasteMsg:
		if m.escapedPath && event.Content != "" {
			m.pathRejected = true
			m.formError = "Clear the escaped path with Ctrl+U before pasting another path."
			return nil
		}
		input = event.Content
	case rejectedPaste:
		m.pathRejected = true
		m.formError = "Cannot preserve path input. Ctrl+U clears. Use a PATH argument if needed."
		return nil
	}
	if m.escapedPath || m.pathRejected {
		// Cursor/blink commands may still update the presentation.
		switch msg.(type) {
		case tea.KeyPressMsg, tea.PasteMsg:
			return nil
		}
	} else if pathNeedsEscape(input) {
		value := []rune(m.path.Value())
		pos := m.path.Position()
		m.setPath(string(value[:pos]) + input + string(value[pos:]))
		return nil
	}
	var cmd tea.Cmd
	m.path, cmd = m.path.Update(msg)
	return cmd
}
