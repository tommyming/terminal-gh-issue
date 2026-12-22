// Package app is the Bubble Tea model behind gh-triage.
package app

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tommyming/terminal-gh-issue/internal/config"
	"github.com/tommyming/terminal-gh-issue/internal/gh"
	"github.com/tommyming/terminal-gh-issue/internal/llm"
)

// Mode is which of the two views is showing.
type Mode int

const (
	Issue  Mode = iota // Mode 1: the issue as GitHub shows it, no AI
	Triage             // Mode 2: AI triage
)

const appName = "gh-triage"

type triageState int

const (
	triageNotRun triageState = iota // never started for this issue
	triageRunning
	triageDone
	triageBlocked // waiting for the user to set up a provider or a credential
	triageFailed
)

// Options configure New. Zero values get sensible defaults.
type Options struct {
	Config    config.Config
	ConfigErr error                         // set when the config file could not be read
	Reload    func() (config.Config, error) // reload on an explicit rerun
	Client    *gh.Client                    // default: the public GitHub API
	Mode      Mode                          // mode for Ref, the URL given on the command line
	Ref       *gh.Ref                       // nil to start with an empty input box
	Open      func(string) error            // opens a URL in the browser
	Copy      func(string) tea.Cmd          // puts text on the clipboard
	Exe       string                        // how to start this program again, for OSC 7577
	Dir       string                        // absolute working directory, for OSC 7577
}

// view is one mode's laid-out document and its scroll position.
type view struct {
	doc         Document
	pos, target float64 // row at the top of the viewport, and where it is heading
	max         float64 // last row that can be at the top
}

type cachedTriage struct {
	text            string
	omitted         int
	timelineOmitted int
}

// Model is the whole application state.
type Model struct {
	cfg      config.Config
	cfgErr   error
	reload   func() (config.Config, error)
	client   *gh.Client
	open     func(string) error
	copy     func(string) tea.Cmd
	exe, dir string

	width, height int
	dark          bool

	input      textinput.Model
	inputFocus bool
	inputErr   string

	mode       Mode
	startURL   string // the URL given on the command line, if any
	autoTriage bool   // it was given with --mode=ai

	mouse   bool
	spinner spinner.Model

	issues map[string]*gh.Issue // fetched issues by canonical URL
	cur    *gh.Issue            // nil while loading or after a failed fetch
	curKey string               // canonical URL of cur
	known  func(string) bool    // Mode 2 link rule for cur

	reqShort    string
	workID      uint64 // identifies the current fetch or triage
	loading     bool
	fetchErr    error
	fetchCancel context.CancelFunc
	fetchDone   *atomic.Int32 // request groups completed, for OSC 7501 progress

	triages       map[string]cachedTriage // finished triage by normalized canonical URL
	prompt        llm.Prompt
	triageState   triageState
	triageText    string
	triageMsg     string
	triageAuthErr bool // blocked because the provider rejected credentials (401/403), not missing config
	triageCancel  context.CancelFunc
	unseen        bool // a triage finished while Mode 2 was not showing

	views   [2]view
	dirty   [2]bool // content changed since the last layout
	sel     int     // index into the active view's links, -1 when none
	ticking bool

	toast       string
	toastID     uint64
	quitting    bool
	interrupted bool // quit while a fetch or a triage was running
}

// New returns the model. Nothing is fetched until Init runs.
func New(o Options) *Model {
	if o.Client == nil {
		o.Client = gh.New(context.Background())
	}
	if o.Open == nil {
		o.Open = openURL
	}
	if o.Copy == nil {
		o.Copy = tea.SetClipboard
	}
	if o.Exe == "" {
		o.Exe = appName
	}
	m := &Model{
		cfg: o.Config, cfgErr: o.ConfigErr, reload: o.Reload, client: o.Client, open: o.Open, copy: o.Copy,
		exe: o.Exe, dir: o.Dir,
		issues: map[string]*gh.Issue{}, triages: map[string]cachedTriage{},
		sel: -1, mouse: true, dark: true, // dark until the terminal answers
		spinner: spinner.New(spinner.WithSpinner(spinner.Dot)),
	}
	m.spinner.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("205"))
	m.input = textinput.New()
	m.input.Placeholder = "https://github.com/owner/repo/issues/123"
	m.input.CharLimit = 2048
	if o.Ref != nil {
		m.input.SetValue(o.Ref.URL())
		m.startURL, m.autoTriage = o.Ref.URL(), o.Mode == Triage
		m.focusInput(false)
	} else {
		m.focusInput(true)
	}
	return m
}

// Init asks the terminal for its background color, loads the URL from the
// command line, and starts the cursor blink.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor}
	if m.startURL != "" {
		ref, err := gh.ParseURL(m.startURL)
		if err == nil {
			cmds = append(cmds, m.load(ref, m.autoTriage))
		}
	}
	if m.inputFocus {
		cmds = append(cmds, textinput.Blink)
	}
	return tea.Batch(cmds...)
}

type (
	fetchedMsg struct {
		id         uint64
		key        string
		issue      *gh.Issue
		err        error
		wantTriage bool // the request was made with --mode=ai
	}
	streamMsg struct {
		id uint64
		ch <-chan llm.Event
		llm.Event
	}
	openedMsg struct{ err error }
	toastMsg  struct{ id uint64 }
	tickMsg   struct{}
)

const (
	frame    = time.Second / 60 // scroll animation tick
	toastFor = 2 * time.Second
)

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m, cmd := m.update(msg)
	return m, cmd
}

func (m *Model) update(msg tea.Msg) (*Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(max(msg.Width-ansi.StringWidth(m.input.Prompt), 0))
		m.relayout()
		return m, nil
	case tea.BackgroundColorMsg:
		m.dark = msg.IsDark()
		m.relayout()
		return m, nil
	case fetchedMsg:
		return m.fetched(msg)
	case streamMsg:
		if msg.id != m.workID || m.triageState != triageRunning {
			return m, nil
		}
		if msg.Err != nil || msg.Done {
			return m.finishTriage(msg.Err)
		}
		m.triageText += msg.Text
		m.dirty[Triage] = true
		return m, waitStream(msg.id, msg.ch)
	case spinner.TickMsg:
		if !m.busy() {
			return m, nil // not busy: let the spinner rest
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	case tickMsg:
		return m.tick()
	case toastMsg:
		if msg.id == m.toastID {
			m.toast = ""
		}
		return m, nil
	case openedMsg:
		if msg.err != nil {
			return m, m.showToast("Could not open the link: " + oneLine(msg.err.Error()))
		}
		return m, nil
	case tea.PasteMsg:
		if !m.inputFocus {
			return m, nil
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	case tea.KeyPressMsg:
		return m.key(msg)
	case tea.MouseWheelMsg:
		if m.mouse {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.scrollBy(-wheelLines)
			case tea.MouseWheelDown:
				m.scrollBy(wheelLines)
			}
		}
		return m, m.animate()
	case tea.MouseClickMsg:
		return m.click(msg)
	default:
		var cmd tea.Cmd // anything else (cursor blinks) belongs to the input box
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
}

func (m *Model) key(k tea.KeyPressMsg) (*Model, tea.Cmd) {
	if m.inputFocus {
		switch k.String() {
		case "ctrl+c":
			return m.quit()
		case "enter":
			return m, m.submit()
		case "ctrl+u":
			m.input.Reset()
			m.inputErr = ""
			return m, nil
		case "tab", "shift+tab", "esc":
			m.focusInput(false)
		}
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(k)
		m.inputErr = ""
		return m, cmd
	}
	switch k.String() {
	case "ctrl+c", "q":
		return m.quit()
	case "tab", "shift+tab":
		m.focusInput(true)
	case "esc":
		m.sel = -1
	case "1":
		return m, m.setMode(Issue)
	case "2":
		return m, m.setMode(Triage)
	case "t":
		return m, m.setMode(Triage - m.mode)
	case "j", "down":
		m.scrollBy(1)
	case "k", "up":
		m.scrollBy(-1)
	case "pgdown", "space":
		m.scrollBy(max(m.viewportHeight()-2, 1))
	case "pgup":
		m.scrollBy(-max(m.viewportHeight()-2, 1))
	case "g", "home":
		m.scrollTo(0)
	case "G", "end":
		m.scrollTo(1 << 30)
	case "n":
		m.selectLink(1)
	case "p":
		m.selectLink(-1)
	case "o", "enter":
		return m, m.openSelected()
	case "y":
		if m.cur != nil {
			return m, tea.Batch(m.copy(m.cur.URL), m.showToast("Copied issue URL"))
		}
	case "m":
		m.mouse = !m.mouse
	case "r":
		if m.mode == Triage && m.triageState != triageRunning {
			if m.reload != nil {
				m.cfg, m.cfgErr = m.reload()
			}
			return m, m.startTriage()
		}
	}
	return m, m.animate()
}

func (m *Model) click(msg tea.MouseClickMsg) (*Model, tea.Cmd) {
	if !m.mouse || msg.Button != tea.MouseLeft || msg.Y < inputH+tabsH {
		return m, nil
	}
	m.focusInput(false)
	if l := m.linkAt(msg.Y-inputH-tabsH, msg.X); l != nil {
		return m, m.openLink(*l)
	}
	return m, nil
}

// ---------- input box and focus ----------

func (m *Model) focusInput(focus bool) {
	m.inputFocus = focus
	if focus {
		m.input.Prompt = styleAsk.Render("› ")
		m.input.Focus()
	} else {
		m.input.Prompt = "  "
		m.input.Blur()
	}
}

// submit validates the URL in the input box and loads it, in Mode 1.
func (m *Model) submit() tea.Cmd {
	ref, err := gh.ParseURL(m.input.Value())
	if err != nil {
		m.inputErr = err.Error()
		if errors.Is(err, gh.ErrNotGitHub) {
			m.inputErr += " in v1"
		}
		return nil
	}
	m.focusInput(false)
	return m.load(ref, false)
}

// ---------- loading ----------

func cacheKey(u string) string { return strings.ToLower(u) }

// load shows ref: from the cache when it was fetched before, else from GitHub.
func (m *Model) load(ref gh.Ref, triage bool) tea.Cmd {
	key := cacheKey(ref.URL())
	m.inputErr, m.sel = "", -1
	m.startURL = "" // --mode=ai applies to the command-line URL only
	m.stopWork()
	m.mode = Issue
	if iss := m.issues[key]; iss != nil {
		m.show(iss)
		if triage {
			return m.setMode(Triage)
		}
		return nil
	}
	m.cur, m.curKey, m.known = nil, "", nil
	m.fetchErr, m.triageMsg, m.triageText, m.triageAuthErr = nil, "", "", false
	m.triageState, m.prompt, m.unseen = triageNotRun, llm.Prompt{}, false
	m.loading, m.reqShort = true, ref.Short()
	id := m.workID
	done := new(atomic.Int32)
	m.fetchDone = done
	ctx, cancel := context.WithCancel(context.Background())
	m.fetchCancel = cancel
	client := m.client
	m.relayout()
	return tea.Batch(func() tea.Msg {
		issue, err := client.Fetch(ctx, ref, func(n, _ int) { done.Store(int32(n)) })
		return fetchedMsg{id: id, key: key, issue: issue, err: err, wantTriage: triage}
	}, m.spinner.Tick)
}

func (m *Model) fetched(msg fetchedMsg) (*Model, tea.Cmd) {
	if !m.loading || msg.id != m.workID {
		return m, nil // a response to a request the user already replaced
	}
	wantTriage := msg.wantTriage || m.mode == Triage
	m.stopWork()
	if msg.err != nil {
		m.fetchErr, m.cur = msg.err, nil
		m.mode = Issue
		m.relayout()
		return m, nil
	}
	// Index under the typed URL and under the canonical one (case-insensitive):
	// GitHub may answer /issues/N for what is really a pull request, or redirect
	// a transferred issue or differently cased owner/repo.
	m.issues[msg.key], m.issues[cacheKey(msg.issue.URL)] = msg.issue, msg.issue
	m.show(msg.issue)
	m.mode = Issue
	if wantTriage {
		return m, m.setMode(Triage)
	}
	return m, nil
}

// show makes iss the current issue and resets everything that is per issue.
func (m *Model) show(iss *gh.Issue) {
	m.cur, m.curKey = iss, iss.URL
	m.known = knownURLs(iss)
	m.input.SetValue(iss.URL)
	m.fetchErr, m.triageMsg, m.triageAuthErr = nil, "", false
	m.triageState, m.triageText = triageNotRun, ""
	m.prompt, m.unseen = llm.Prompt{}, false
	if cached, ok := m.triages[cacheKey(m.curKey)]; ok {
		m.triageState, m.triageText = triageDone, cached.text
		m.prompt.Omitted, m.prompt.TimelineOmitted = cached.omitted, cached.timelineOmitted
	}
	m.views, m.sel = [2]view{}, -1
	m.relayout()
}

// ---------- triage ----------

func (m *Model) setMode(mode Mode) tea.Cmd {
	if mode == m.mode {
		return nil
	}
	m.mode, m.sel = mode, -1
	if mode == Triage {
		m.unseen = false
		if m.cur != nil && m.triageState == triageNotRun {
			return m.startTriage() // lazy: the first visit is what starts the LLM
		}
	}
	return m.animate()
}

func (m *Model) startTriage() tea.Cmd {
	if m.cur == nil {
		return nil
	}
	m.sel = -1
	m.triageText = ""
	m.triageAuthErr = false
	if m.cfgErr != nil {
		m.block(m.cfgErr.Error())
		return nil
	}
	if err := llm.Check(m.cfg.LLM); err != nil {
		m.block(err.Error())
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	m.triageCancel = cancel
	m.prompt = llm.Build(m.cur)
	m.triageState, m.triageMsg, m.triageText = triageRunning, "", ""
	m.dirty[Triage] = true
	m.workID++
	id, cfg, p := m.workID, m.cfg.LLM, m.prompt
	return tea.Batch(func() tea.Msg {
		ch, err := llm.Stream(ctx, cfg, p.System, p.User)
		if err != nil {
			return streamMsg{id: id, Event: llm.Event{Err: err}}
		}
		return waitStream(id, ch)()
	}, m.spinner.Tick)
}

func (m *Model) block(reason string) {
	m.triageState, m.triageMsg = triageBlocked, reason
	m.dirty[Triage] = true
}

// waitStream delivers one event of a triage stream; Update asks for the next.
func waitStream(id uint64, ch <-chan llm.Event) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			ev.Err = errors.New("the LLM stream closed before completion")
		}
		return streamMsg{id, ch, ev}
	}
}

func (m *Model) finishTriage(err error) (*Model, tea.Cmd) {
	if m.triageCancel != nil {
		m.triageCancel()
		m.triageCancel = nil
	}
	if err == nil && strings.TrimSpace(m.triageText) == "" {
		err = errors.New("the model returned an empty report")
	}
	if err == nil {
		m.triageState = triageDone
		m.triageAuthErr = false
		m.triages[cacheKey(m.curKey)] = cachedTriage{text: m.triageText, omitted: m.prompt.Omitted, timelineOmitted: m.prompt.TimelineOmitted}
		m.unseen = m.mode != Triage
	} else {
		m.triageMsg = oneLine(gh.Sanitize(err.Error()))
		m.triageState = triageFailed
		m.triageAuthErr = false
		var e *llm.Error
		if errors.As(err, &e) && e.Kind == llm.Auth {
			m.triageState = triageBlocked // the user must fix the credential
			m.triageAuthErr = true
		}
	}
	m.dirty[Triage] = true
	return m, nil
}

// ---------- scrolling and links ----------

const wheelLines = 3

func (m *Model) viewportHeight() int { return max(m.height-inputH-tabsH-footerH, 1) }

func (m *Model) scrollBy(n int) {
	v := &m.views[m.mode]
	m.ensureLaidOut()
	base := v.target
	if math.Abs(v.target-v.pos) > float64(max(m.viewportHeight(), wheelLines)) &&
		((n > 0 && v.target < v.pos) || (n < 0 && v.target > v.pos)) {
		base = v.pos
	}
	v.target = clamp(base+float64(n), 0, v.max)
}

func (m *Model) scrollTo(row float64) {
	v := &m.views[m.mode]
	m.ensureLaidOut()
	v.target = clamp(row, 0, v.max)
}

// after schedules a message in d. Tests replace it so they never wait.
//
// tea.Tick starts its timer when it is called, not when the returned command
// runs, so it must be called for every message: a command built once and
// reused fires a single time and then blocks forever.
var after = tea.Tick

// animate keeps the 60 FPS tick running while a view is still moving.
func (m *Model) animate() tea.Cmd {
	if m.ticking || !m.moving() {
		return nil
	}
	m.ticking = true
	return after(frame, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m *Model) showToast(msg string) tea.Cmd {
	m.toastID++
	m.toast = msg
	id := m.toastID
	return after(toastFor, func(time.Time) tea.Msg { return toastMsg{id: id} })
}

func (m *Model) tick() (*Model, tea.Cmd) {
	m.ticking = false
	for i := range m.views {
		v := &m.views[i]
		switch d := v.target - v.pos; {
		case d > 0:
			step := max(1.0, math.Ceil(d/6))
			v.pos = min(v.pos+step, v.target)
		case d < 0:
			step := max(1.0, math.Ceil(-d/6))
			v.pos = max(v.pos-step, v.target)
		}
	}
	return m, m.animate()
}

func (m *Model) moving() bool {
	for i := range m.views {
		if m.views[i].pos != m.views[i].target {
			return true
		}
	}
	return false
}

// selectLink moves the highlight to the next link in dir, wrapping around,
// and scrolls to keep it visible.
func (m *Model) selectLink(dir int) {
	m.ensureLaidOut()
	links := m.views[m.mode].doc.Links
	if len(links) == 0 {
		m.sel = -1
		return
	}
	if m.sel < 0 {
		m.sel = 0
		if dir < 0 {
			m.sel = len(links) - 1
		}
	} else {
		// A link wrapped over several rows is one stop, not several.
		a, b := linkGroup(links, m.sel)
		if dir > 0 {
			m.sel = (b + 1) % len(links)
		} else {
			m.sel = (a - 1 + len(links)) % len(links)
		}
	}
	a, b := linkGroup(links, m.sel)
	first, last := float64(links[a].Row), float64(links[b].Row)
	v := &m.views[m.mode]
	height := float64(m.viewportHeight())
	switch {
	case first < v.pos || last-first >= height:
		v.target = first
	case last >= v.pos+height:
		v.target = last + 1 - height
	default:
		v.target = v.pos
	}
}

// linkGroup returns the first and last index of the segments that belong to
// the same logical link as i.
func linkGroup(links []Link, i int) (int, int) {
	g := links[i].Group
	a, b := i, i
	for a > 0 && links[a-1].Group == g {
		a--
	}
	for b < len(links)-1 && links[b+1].Group == g {
		b++
	}
	return a, b
}

// linkOccurrence returns how many distinct logical links with the same URL
// precede links[i].
func linkOccurrence(links []Link, i int) int {
	targetURL := links[i].URL
	targetGroup := links[i].Group
	occ, lastGroup := 0, -1
	for _, l := range links {
		if l.Group == targetGroup {
			return occ
		}
		if l.Group != lastGroup {
			lastGroup = l.Group
			if l.URL == targetURL {
				occ++
			}
		}
	}
	return occ
}

// findLinkOccurrence returns the first segment index of the occ-th distinct
// logical link with url, or -1 if no such link exists.
func findLinkOccurrence(links []Link, targetURL string, occ int) int {
	seen, lastGroup := 0, -1
	for i, l := range links {
		if l.Group != lastGroup {
			lastGroup = l.Group
			if l.URL == targetURL {
				if seen == occ {
					return i
				}
				seen++
			}
		}
	}
	return -1
}

// linkAt returns the link under a cell of the viewport, or nil.
func (m *Model) linkAt(row, col int) *Link {
	if row < 0 || row >= m.viewportHeight() || m.width < minW || m.height < minH {
		return nil
	}
	m.ensureLaidOut()
	v := m.views[m.mode]
	row += int(v.pos)
	for i := range v.doc.Links {
		if l := &v.doc.Links[i]; l.Row == row && l.Col <= col && col < l.Col+l.Width {
			return l
		}
	}
	return nil
}

func (m *Model) openSelected() tea.Cmd {
	m.ensureLaidOut()
	links := m.views[m.mode].doc.Links
	if m.sel < 0 || m.sel >= len(links) {
		m.sel = -1
		return nil
	}
	return m.openLink(links[m.sel])
}

func (m *Model) openLink(l Link) tea.Cmd {
	open := m.open
	return func() tea.Msg { return openedMsg{open(l.URL)} }
}

// ---------- layout ----------

func (m *Model) relayout() { m.dirty = [2]bool{true, true} }

// ensureLaidOut rebuilds the documents whose content changed. It runs in View
// so a streaming triage is re-rendered at most once per frame.
func (m *Model) ensureLaidOut() {
	for mode := range m.views {
		if !m.dirty[mode] {
			continue
		}
		v := &m.views[mode]
		allow, content := func(string) bool { return false }, ""
		switch Mode(mode) {
		case Issue:
			allow, content = httpOnly, m.issueContent()
		case Triage:
			if m.known != nil {
				allow = m.known
			}
			content = m.triageContent()
		}
		var selURL string
		selOcc := -1
		if Mode(mode) == m.mode && m.sel >= 0 && m.sel < len(v.doc.Links) {
			selURL = v.doc.Links[m.sel].URL
			selOcc = linkOccurrence(v.doc.Links, m.sel)
		}
		v.doc = Layout(content, max(m.width, 1), allow)
		v.max = float64(max(len(v.doc.Rows)-m.viewportHeight(), 0))
		v.pos, v.target = min(v.pos, v.max), min(v.target, v.max)
		if Mode(mode) == m.mode && m.sel >= 0 {
			if selOcc >= 0 {
				m.sel = findLinkOccurrence(v.doc.Links, selURL, selOcc)
			} else if m.sel >= len(v.doc.Links) {
				m.sel = -1
			}
		}
		m.dirty[mode] = false
	}
}

// issueContent is the Mode 1 document: the issue, or why there is none.
func (m *Model) issueContent() string {
	switch {
	case m.cur != nil:
		return issueContent(m.cur, m.width, m.dark)
	case m.loading:
		return styleMeta.Render("Fetching " + m.reqShort + "…")
	case m.fetchErr != nil:
		return m.fetchErrorContent()
	default:
		return styleMeta.Render("Paste a GitHub issue or pull request URL above and press Enter.")
	}
}

func (m *Model) fetchErrorContent() string {
	hint := "Press Tab to edit the URL."
	var ghErr *gh.Error
	if errors.As(m.fetchErr, &ghErr) && ghErr.RateLimit == nil {
		switch ghErr.StatusCode {
		case http.StatusUnauthorized:
			hint = "Check or unset GITHUB_TOKEN, or run gh auth login."
		case http.StatusNotFound:
			hint = "Check the URL. A private repository needs a token: set GITHUB_TOKEN."
		}
	}
	return styleError.Render("✗ Could not load "+m.reqShort) + "\n\n" +
		m.fetchErr.Error() + "\n\n" + styleMeta.Render(hint)
}

// ---------- miscellany ----------

func (m *Model) busy() bool { return m.loading || m.triageState == triageRunning }

func (m *Model) stopWork() {
	m.workID++
	if m.fetchCancel != nil {
		m.fetchCancel()
	}
	if m.triageCancel != nil {
		m.triageCancel()
	}
	m.fetchCancel, m.triageCancel, m.loading = nil, nil, false
	if m.triageState == triageRunning {
		m.triageState = triageNotRun
	}
}

// quit stops background work and exits. The last View then reports no resume
// command (so the terminal does not bring the viewer back) and, if work was
// interrupted, the idle state. A finished done or error record is left for
// the terminal to show.
func (m *Model) quit() (*Model, tea.Cmd) {
	m.quitting = true
	m.interrupted = m.busy() // before stopWork makes the model look idle
	m.stopWork()
	m.focusInput(false)
	return m, tea.Quit
}

func clamp(x, lo, hi float64) float64 { return max(lo, min(hi, x)) }
