package app

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// keyCheck is one key and the test for what it does. README.md and PLAN.md
// document exactly these keys, spelled as doc says.
type keyCheck struct {
	doc   string                  // the key as the docs spell it
	press string                  // the key as key() spells it; "" for doc
	focus bool                    // start with the URL input focused
	setup func(h *harness)        // arranges the state the key acts on
	check func(h *harness) string // "" when the key did what the docs say
}

var keyChecks = []keyCheck{
	{doc: "Tab", press: "tab", check: inputFocused},
	{doc: "Shift+Tab", press: "shift+tab", check: inputFocused},
	{doc: "Esc", press: "esc", focus: true, check: contentFocused},
	{doc: "Esc", press: "esc", setup: selectLink, check: selection(-1)},
	{doc: "Enter", press: "enter", focus: true, setup: typedURL, check: loaded},
	{doc: "Enter", press: "enter", setup: selectLink, check: opened(docsURL)},
	{doc: "Ctrl+U", press: "ctrl+u", focus: true, setup: typedURL, check: inputCleared},
	{doc: "Ctrl+C", press: "ctrl+c", check: quits},
	{doc: "Ctrl+C", press: "ctrl+c", focus: true, check: quits},
	{doc: "q", check: quits},
	{doc: "1", setup: triage, check: inMode(Issue)},
	{doc: "2", check: inMode(Triage)},
	{doc: "t", check: inMode(Triage)},
	{doc: "j", check: scrollTarget(1)},
	{doc: "↓", press: "down", check: scrollTarget(1)},
	{doc: "k", setup: atBottom, check: scrollOffset(-1)},
	{doc: "↑", press: "up", setup: atBottom, check: scrollOffset(-1)},
	{doc: "PgUp", press: "pgup", setup: atBottom, check: scrollOffset(-5)},
	{doc: "PgDn", press: "pgdown", check: scrollTarget(5)},
	{doc: "Space", press: "space", check: scrollTarget(5)},
	{doc: "g", setup: atBottom, check: scrollTarget(0)},
	{doc: "Home", press: "home", setup: atBottom, check: scrollTarget(0)},
	{doc: "G", check: scrollOffset(0)},
	{doc: "End", press: "end", check: scrollOffset(0)},
	{doc: "n", setup: selectLink, check: selection(1)},
	{doc: "p", setup: selectLink, check: lastSelected},
	{doc: "o", setup: selectLink, check: opened(docsURL)},
	{doc: "y", check: copied},
	{doc: "m", check: mouseReleased},
	{doc: "r", setup: triage, check: reran},
}

func selectLink(h *harness) { h.send(key("n")) }
func typedURL(h *harness)   { h.m.input.SetValue(issueURL) }
func triage(h *harness)     { h.send(key("2")) }

// atBottom scrolls Issue View to its last row.
func atBottom(h *harness) {
	v := &h.m.views[Issue]
	h.send(key("G"))
	for range 1000 {
		if v.pos == v.max {
			return
		}
		h.send(tickMsg{})
	}
}

func inputFocused(h *harness) string {
	if !h.m.inputFocus {
		return "the URL input did not get focus"
	}
	return ""
}

func contentFocused(h *harness) string {
	if h.m.inputFocus {
		return "the URL input kept focus"
	}
	return ""
}

func selection(want int) func(*harness) string {
	return func(h *harness) string {
		if h.m.sel != want {
			return fmt.Sprintf("selected link %d, want %d", h.m.sel, want)
		}
		return ""
	}
}

func lastSelected(h *harness) string {
	if want := len(h.links()) - 1; h.m.sel != want {
		return fmt.Sprintf("selected link %d, want %d", h.m.sel, want)
	}
	return ""
}

func loaded(h *harness) string {
	if h.m.cur == nil || h.m.inputFocus {
		return fmt.Sprintf("URL not loaded: issue %v, input focused %v", h.m.cur != nil, h.m.inputFocus)
	}
	return ""
}

func inputCleared(h *harness) string {
	if v := h.m.input.Value(); v != "" {
		return fmt.Sprintf("input still holds %q", v)
	}
	return ""
}

func quits(h *harness) string {
	if h.quits != 1 {
		return fmt.Sprintf("quit %d times", h.quits)
	}
	return ""
}

func inMode(mode Mode) func(*harness) string {
	return func(h *harness) string {
		if h.m.mode != mode {
			return fmt.Sprintf("mode %d, want %d", h.m.mode, mode)
		}
		return ""
	}
}

func scrollTarget(want float64) func(*harness) string {
	return func(h *harness) string {
		if v := &h.m.views[Issue]; v.target != want {
			return fmt.Sprintf("scroll target %v, want %v", v.target, want)
		}
		return ""
	}
}

// scrollOffset wants the scroll target at max plus offset.
func scrollOffset(offset float64) func(*harness) string {
	return func(h *harness) string {
		if v := &h.m.views[Issue]; v.target != v.max+offset {
			return fmt.Sprintf("scroll target %v, want %v", v.target, v.max+offset)
		}
		return ""
	}
}

func opened(url string) func(*harness) string {
	return func(h *harness) string {
		if !slices.Equal(h.opened, []string{url}) {
			return fmt.Sprintf("opened %q", h.opened)
		}
		return ""
	}
}

func copied(h *harness) string {
	if !slices.Equal(h.copied, []string{issueURL}) {
		return fmt.Sprintf("copied %q", h.copied)
	}
	return ""
}

func mouseReleased(h *harness) string {
	if h.m.mouse || h.m.View().MouseMode != tea.MouseModeNone {
		return "mouse capture is still on"
	}
	return ""
}

func reran(h *harness) string {
	if h.f.llmHits != 2 {
		return fmt.Sprintf("LLM was asked %d times, want 2", h.f.llmHits)
	}
	return ""
}

// TestDocumentedKeys checks every documented key against the model, then
// that README.md and PLAN.md list exactly those keys.
func TestDocumentedKeys(t *testing.T) {
	for _, kc := range keyChecks {
		t.Run(kc.doc, func(t *testing.T) {
			f := newFake(t)
			h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
			h.send(tea.WindowSizeMsg{Width: 40, Height: 12}) // 7 viewport rows, so the document scrolls
			h.pump(h.m.Init())
			h.m.View()
			if kc.focus {
				h.m.focusInput(true)
			}
			if kc.setup != nil {
				kc.setup(h)
			}
			press := kc.press
			if press == "" {
				press = kc.doc
			}
			h.send(key(press))
			if msg := kc.check(h); msg != "" {
				t.Errorf("%s: %s", kc.doc, msg)
			}
		})
	}

	var want []string
	for _, kc := range keyChecks {
		if !slices.Contains(want, kc.doc) {
			want = append(want, kc.doc)
		}
	}
	slices.Sort(want)
	// A key cell lists each key next to the key it shares an action with.
	cell := regexp.MustCompile("`[^`]+`|[↑↓]")
	for _, name := range []string{"README.md", "PLAN.md"} {
		var got []string
		for _, row := range keyTable(t, name) {
			toks := cell.FindAllString(strings.Split(row, "|")[1], -1)
			for i, tok := range toks {
				if tok == "↑" || tok == "↓" {
					continue
				}
				k := strings.Trim(tok, "`")
				if !slices.Contains(got, k) {
					got = append(got, k)
				}
				if i+1 >= len(toks) {
					continue
				}
				// j scrolls down and k scrolls up, as the j and k cases above check.
				if next := strings.Trim(toks[i+1], "`"); (k == "j" && next != "↓") || (k == "k" && next != "↑") {
					t.Errorf("%s pairs %s with %s", name, k, next)
				}
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s documents keys %q, want %q", name, got, want)
		}
	}

	// The footer hint names the same directions.
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
	h.start()
	if text := h.text(); !strings.Contains(text, "j↓/k↑") {
		t.Errorf("footer lacks the j and k hint:\n%s", text)
	}
}

// keyTable returns the rows of the key table in name, a document in the
// repository root.
func keyTable(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "| Key") {
			continue
		}
		var rows []string
		for _, row := range lines[i+2:] { // past the header and its rule
			if !strings.HasPrefix(strings.TrimSpace(row), "|") {
				break
			}
			rows = append(rows, row)
		}
		return rows
	}
	t.Fatalf("%s has no key table", name)
	return nil
}
