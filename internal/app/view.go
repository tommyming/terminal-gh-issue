package app

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Layout in screen rows.
const (
	inputH, tabsH, footerH = 3, 1, 1
	minW, minH             = 40, 12
)

// View is one frame: input bar, mode tabs, viewport, footer.
func (m *Model) View() tea.View {
	v := tea.View{AltScreen: true}
	if m.mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	v.ProgramStatus = m.status()
	v.ProgramResume = m.resume()
	v.WindowTitle = m.windowTitle()
	if m.width < minW || m.height < minH {
		v.MouseMode = tea.MouseModeNone
		v.Content = fmt.Sprintf("Terminal too small for %s: need at least %d×%d, have %d×%d.",
			appName, minW, minH, m.width, m.height)
		return v
	}
	m.ensureLaidOut()
	lines := make([]string, 0, m.height)
	lines = append(lines, m.inputBar()...)
	lines = append(lines, m.tabBar())
	lines = append(lines, m.viewportLines()...)
	lines = append(lines, m.footer())
	v.Content = strings.Join(lines, "\n")
	return v
}

// fit keeps a line to one screen row of at most the terminal's width.
func (m *Model) fit(line string) string { return ansi.Truncate(line, m.width, "") }

func (m *Model) inputBar() []string {
	label := styleTitle.Render("Issue URL")
	head := label + styleMeta.Render(" "+strings.Repeat("─", max(m.width-ansi.StringWidth(label), 1)))
	note := styleMeta.Render("Tab edits the URL")
	if m.inputFocus {
		note = styleMeta.Render("Enter opens the URL · Ctrl+U clears · Tab moves to the content")
	}
	switch {
	case m.loading:
		note = m.spinner.View() + " Fetching " + m.reqShort + "…"
	case m.inputErr != "":
		note = styleError.Render("✗ " + m.inputErr)
	}
	return []string{m.fit(head), m.fit(m.input.View()), m.fit(note)}
}

func (m *Model) tabBar() string {
	parts := make([]string, 2)
	for i, name := range []string{"[1] Issue (No-AI)", "[2] AI Triage"} {
		if Mode(i) == m.mode {
			parts[i] = styleTab.Render(name)
		} else {
			parts[i] = styleDim.Render(name)
		}
	}
	return m.fit(strings.Join(parts, styleDim.Render("   ")))
}

// viewportLines are the rows of the active document that fit on screen, with
// the selected link, if any, in reverse video.
func (m *Model) viewportLines() []string {
	v := &m.views[m.mode]
	h := m.viewportHeight()
	first := int(v.pos)
	a, b := 0, -1 // empty range: no link selected
	if m.sel >= 0 && m.sel < len(v.doc.Links) {
		a, b = linkGroup(v.doc.Links, m.sel)
	}
	lines := make([]string, 0, h)
	for i := first; i < min(first+h, len(v.doc.Rows)); i++ {
		row := v.doc.Rows[i]
		// Highlight right-to-left so earlier byte offsets stay valid when a
		// logical link spans multiple adjacent segments on the same row.
		for k := b; k >= a; k-- {
			if l := v.doc.Links[k]; l.Row == i {
				row = Highlight(row, l)
			}
		}
		lines = append(lines, m.fit(row))
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lines
}

// Key hints, most important first: on a narrow terminal the footer keeps
// as many as fit and drops the rest from the end.
var (
	hints       = []string{"1/2 mode", "Tab focus", "j↑/k↓", "n/p link", "o open", "y copy URL", "m mouse", "q quit"}
	triageHints = []string{"1/2 mode", "r rerun", "Tab focus", "j↑/k↓", "n/p link", "o open", "y copy URL", "m mouse", "q quit"}
)

// footer shows mode, progress, position, and as many key hints as fit. On a
// narrow (mobile) terminal the hints go first; the status stays.
func (m *Model) footer() string {
	left, right := "Issue (No-AI)", hints
	if m.mode == Triage {
		left, right = "Triage", triageHints
		if m.cfg.LLM.Model != "" {
			left += " · " + ansi.Truncate(m.cfg.LLM.ProviderName()+"/"+m.cfg.LLM.Model, max(m.width-37, 7), "…")
		}
	}
	if m.loading || (m.triageState == triageRunning && m.triageText == "") {
		left = m.spinner.View() + " " + left
	}
	left += " · " + m.scrollLabel() + " · mouse:"
	if m.mouse {
		left += "on"
	} else {
		left += "off"
	}
	switch {
	case m.toast != "":
		left += " · " + m.toast
	case m.sel >= 0 && m.sel < len(m.views[m.mode].doc.Links):
		left += " · " + m.views[m.mode].doc.Links[m.sel].URL
	}
	// Drop hints from the end until they fit beside the status.
	for n := len(right); n >= 0; n-- {
		shown := styleDim.Render(strings.Join(right[:n], " · "))
		if pad := m.width - ansi.StringWidth(left) - ansi.StringWidth(shown); pad >= 2 {
			return m.fit(left + strings.Repeat(" ", pad) + shown)
		}
	}
	return m.fit(left)
}

func (m *Model) scrollLabel() string {
	v := &m.views[m.mode]
	if v.max <= 0 {
		return "all"
	}
	return fmt.Sprintf("%d%%", int(100*v.pos/v.max))
}
