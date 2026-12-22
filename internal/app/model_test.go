package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/cursor"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"
	"github.com/hinshun/vt10x"

	"github.com/tommyming/terminal-gh-issue/internal/config"
	"github.com/tommyming/terminal-gh-issue/internal/gh"
	"github.com/tommyming/terminal-gh-issue/internal/llm"
)

const (
	docsURL  = "https://docs.example/start"
	ciURL    = "https://ci.example/logs"
	prURL    = "https://github.com/o/r/pull/7"
	issueURL = "https://github.com/o/r/issues/1"
)

// fake serves one issue (with a link, an autolink and a javascript: link),
// one comment, a timeline, and a canned LLM answer.
type fake struct {
	ghClient            *gh.Client
	llmConfig           config.LLM
	ghHits, llmHits     int
	ghStatus, llmStatus int           // non-zero: answer with this status
	llmText             string        // what the LLM streams
	body                string        // the issue body
	gate, started       chan struct{} // when gate is set, GitHub answers only after it closes
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{}
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.ghHits++
		if f.started != nil {
			f.started <- struct{}{}
		}
		if f.gate != nil {
			<-f.gate
		}
		if f.ghStatus != 0 {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "1800000000")
			w.WriteHeader(f.ghStatus)
			fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/comments"):
			fmt.Fprint(w, `[{"user":{"login":"bob"},"created_at":"2026-11-02T11:00:00Z","body":"Repro: run make, then see [logs](`+ciURL+`).","html_url":"`+issueURL+`#issuecomment-10"}]`)
		case strings.HasSuffix(r.URL.Path, "/timeline"):
			fmt.Fprint(w, `[{"event":"labeled","actor":{"login":"carol"},"label":{"name":"bug"},"created_at":"2026-11-01T00:00:00Z"},{"event":"commented","actor":{"login":"x"},"created_at":"2026-11-01T00:00:00Z"}]`)
		default:
			fmt.Fprint(w, `{"number":1,"title":"Fails on start","state":"open","user":{"login":"alice"},"created_at":"2026-11-02T10:00:00Z","labels":[{"name":"bug"}],"body":`+jsonBody(f.body)+`,"html_url":"`+issueURL+`"}`)
		}
	}))
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.llmHits++
		if f.llmStatus != 0 {
			w.WriteHeader(f.llmStatus)
			kind := "api_error"
			if f.llmStatus == 401 {
				kind = "invalid_api_key"
			}
			fmt.Fprintf(w, `{"error":{"message":"nope","type":%q}}`, kind)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": f.llmText}}}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
	}))
	t.Cleanup(func() { ghSrv.Close(); llmSrv.Close() })
	f.ghClient = &gh.Client{BaseURL: ghSrv.URL, HTTP: ghSrv.Client()}
	f.llmConfig = config.LLM{Provider: "openai", BaseURL: llmSrv.URL + "/v1", Model: "test-model", APIKey: "k"}
	f.llmText = "## Summary\n\n- **Problem:** It fails.\n\nSee [docs](" + docsURL + ") and [evil](https://evil.example/pwn).\n"
	f.body = "Fails on start. See [docs](" + docsURL + "), <" + prURL + "> and [bad](javascript:alert(1)).\n\n- step one\n- step two"
	return f
}

// jsonBody encodes text for splicing into the fake's hand-written JSON.
func jsonBody(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// harness drives a Model synchronously: commands run at once and their
// messages are delivered until the model rests.
type harness struct {
	t      *testing.T
	m      *Model
	f      *fake
	opened []string
	copied []string
	quits  int
}

// newHarness wires a Model to f. llm is the LLM configuration it starts with.
func newHarness(t *testing.T, f *fake, o Options, llm config.LLM) *harness {
	t.Helper()
	oldAfter := after
	t.Cleanup(func() { after = oldAfter })
	after = func(time.Duration, func(time.Time) tea.Msg) tea.Cmd { return nil } // tests step time themselves

	h := &harness{t: t, f: f}
	if o.Client == nil {
		o.Client = f.ghClient
	}
	o.Config = config.Config{LLM: llm}
	o.Open = func(url string) error { h.opened = append(h.opened, url); return nil }
	o.Copy = func(s string) tea.Cmd { h.copied = append(h.copied, s); return nil }
	o.Exe, o.Dir = "gh-triage", "/tmp"
	h.m = New(o)
	return h
}

func (h *harness) send(msg tea.Msg) {
	var cmd tea.Cmd
	h.m, cmd = h.m.update(msg)
	h.pump(cmd)
}

// pump runs cmd and delivers its message, and so on until the model rests.
func (h *harness) pump(cmd tea.Cmd) {
	h.t.Helper()
	for cmd != nil {
		msg := cmd()
		switch msg := msg.(type) {
		case nil:
			return
		case tea.BatchMsg:
			for _, c := range msg {
				h.pump(c)
			}
			return
		case tea.QuitMsg:
			h.quits++
			return
		case cursor.BlinkMsg:
			// The input's cursor re-arms a half-second blink timer each time
			// it gets one of these. Bubble Tea runs those in the background;
			// this harness would loop on them, so it stops here instead.
			return
		}
		h.m, cmd = h.m.update(msg)
	}
}

// start sizes the terminal and runs Init, which loads the command-line URL.
func (h *harness) start() {
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	h.pump(h.m.Init())
}

// write types text into the input box, one key at a time.
func (h *harness) write(s string) {
	for _, r := range s {
		h.send(key(string(r)))
	}
}

func (h *harness) text() string { return ansi.Strip(h.m.View().Content) }

func (h *harness) links() []Link { return h.m.views[h.m.mode].doc.Links }

func key(s string) tea.KeyPressMsg {
	codes := map[string]rune{
		"enter": tea.KeyEnter, "tab": tea.KeyTab, "esc": tea.KeyEscape, "up": tea.KeyUp, "down": tea.KeyDown,
		"pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd, "space": tea.KeySpace,
	}
	if s == "shift+tab" {
		return tea.KeyPressMsg(tea.Key{Code: tea.KeyTab, Mod: tea.ModShift})
	}
	if s == "ctrl+c" {
		return tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl})
	}
	if c, ok := codes[s]; ok {
		return tea.KeyPressMsg(tea.Key{Code: c})
	}
	return tea.KeyPressMsg(tea.Key{Code: []rune(s)[0], Text: s})
}

func ref() *gh.Ref { return &gh.Ref{Owner: "o", Repo: "r", Number: 1} }

func TestStartupAndIssueView(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
	h.start()
	if h.m.cur == nil || h.m.curKey != issueURL || h.m.loading {
		t.Fatalf("issue not loaded: %+v", h.m.cur)
	}
	if f.ghHits != 3 || f.llmHits != 0 {
		t.Fatalf("GitHub hits %d, LLM hits %d", f.ghHits, f.llmHits)
	}
	v := h.m.View()
	if v.WindowTitle != "o/r#1 · gh-triage" || !v.AltScreen || v.MouseMode != tea.MouseModeCellMotion {
		t.Errorf("view: title %q, alt %v, mouse %v", v.WindowTitle, v.AltScreen, v.MouseMode)
	}
	if r := v.ProgramResume; r == nil || strings.Join(r.Args, " ") != "gh-triage --mode=raw "+issueURL || r.Dir != "/tmp" {
		t.Errorf("resume = %+v", r)
	}
	if s := v.ProgramStatus; s.State != tea.ProgramStateIdle || s.Message != "Viewing o/r#1" || s.App != "gh-triage" {
		t.Errorf("status = %+v", s)
	}
	if h.m.inputFocus || h.m.input.Value() != issueURL {
		t.Errorf("input: focused %v, value %q", h.m.inputFocus, h.m.input.Value())
	}

	text := h.text()
	for _, want := range []string{"Issue URL", issueURL, "[1] Issue (No-AI)", "[2] AI Triage", "Fails on start",
		"#1 · Open · opened by @alice", "[bug]", "step one", "@bob", "Repro: run make", "@carol labeled this \"bug\"", "mouse:on"} {
		if !strings.Contains(text, want) {
			t.Errorf("screen lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "commented this") { // the timeline's "commented" event is not shown twice
		t.Errorf("commented event shown:\n%s", text)
	}
	var urls []string
	for _, l := range h.links() {
		urls = append(urls, l.URL)
	}
	if got := strings.Join(urls, " "); got != docsURL+" "+prURL+" "+ciURL {
		t.Errorf("links = %s", got)
	}
	// Every row fits the terminal and the frame is exactly the terminal's height.
	if got := len(strings.Split(v.Content, "\n")); got != 24 {
		t.Errorf("frame has %d rows", got)
	}
	for i, row := range h.m.views[Issue].doc.Rows {
		if ansi.StringWidth(row) > 80 {
			t.Errorf("row %d is %d cells wide", i, ansi.StringWidth(row))
		}
	}
}

func TestInputValidationAndSubmit(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{}, f.llmConfig)
	h.start()
	if !h.m.inputFocus {
		t.Fatal("input should have focus without a command-line URL")
	}
	h.write("hello")
	h.send(key("enter"))
	if h.m.inputErr == "" || f.ghHits != 0 || h.m.inputFocus != true {
		t.Fatalf("err %q, hits %d, focus %v", h.m.inputErr, f.ghHits, h.m.inputFocus)
	}
	if text := h.text(); !strings.Contains(text, "✗ not a GitHub issue") {
		t.Errorf("no visible validation error:\n%s", text)
	}
	h.write(" ") // typing clears the error
	if h.m.inputErr != "" {
		t.Errorf("error not cleared while typing: %q", h.m.inputErr)
	}
	h.m.input.SetValue("https://gitlab.com/a/b/issues/1")
	h.send(key("enter"))
	if !strings.Contains(h.m.inputErr, "only github.com") || !strings.Contains(h.m.inputErr, "in v1") {
		t.Errorf("err = %q", h.m.inputErr)
	}
	h.m.input.SetValue("  github.com/o/r/pull/1  ")
	h.send(key("enter"))
	if h.m.cur == nil || h.m.inputFocus || h.m.inputErr != "" || h.m.input.Value() != issueURL {
		t.Errorf("not loaded: cur %v, focus %v, err %q", h.m.cur, h.m.inputFocus, h.m.inputErr)
	}
	// Re-entering the same URL (even with different case) uses the cache.
	h.send(key("tab"))
	h.m.input.SetValue("https://github.com/O/R/issues/1")
	h.send(key("enter"))
	if f.ghHits != 3 {
		t.Errorf("refetched: %d GitHub hits", f.ghHits)
	}
	h.send(key("esc"))
	if h.m.inputFocus {
		t.Error("esc should leave the input box")
	}
}

func TestTriageIsLazyAndCached(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
	h.start()
	h.send(key("2"))
	if f.llmHits != 1 || h.m.mode != Triage || h.m.triageState != triageDone {
		t.Fatalf("hits %d, mode %v, state %v", f.llmHits, h.m.mode, h.m.triageState)
	}
	s := h.m.View().ProgramStatus
	if s.State != tea.ProgramStateDone || s.Message != "Triage ready for o/r#1" {
		t.Errorf("status = %+v", s)
	}
	if r := h.m.View().ProgramResume; r == nil || r.Args[1] != "--mode=ai" {
		t.Errorf("resume = %+v", r)
	}
	var urls []string
	for _, l := range h.links() {
		urls = append(urls, l.URL)
	}
	if got := strings.Join(urls, " "); got != docsURL { // the invented link is plain text
		t.Errorf("links = %s", got)
	}
	if text := h.text(); !strings.Contains(text, "Problem: It fails.") || !strings.Contains(text, "evil") || !strings.Contains(text, "test-model") || !strings.Contains(text, "r rerun") {
		t.Errorf("triage screen:\n%s", text)
	}

	h.send(key("1"))
	if s := h.m.View().ProgramStatus; s.State != tea.ProgramStateIdle || s.Message != "Viewing o/r#1" {
		t.Errorf("back in mode 1: %+v", s)
	}
	h.send(key("t")) // toggles back to triage
	if h.m.mode != Triage || f.llmHits != 1 {
		t.Errorf("mode %v, hits %d: cache not used", h.m.mode, f.llmHits)
	}
	h.send(key("r"))
	if f.llmHits != 2 || h.m.triageState != triageDone {
		t.Errorf("r did not re-run: hits %d, state %v", f.llmHits, h.m.triageState)
	}
	h.send(key("1"))
	h.send(key("r"))
	if f.llmHits != 2 {
		t.Errorf("r must not run in mode 1: %d hits", f.llmHits)
	}
}

func TestTriageStartsWithModeAI(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref(), Mode: Triage}, f.llmConfig)
	h.start()
	if f.llmHits != 1 || h.m.mode != Triage || h.m.triageState != triageDone {
		t.Fatalf("hits %d, mode %v, state %v", f.llmHits, h.m.mode, h.m.triageState)
	}
	// --mode=ai applies to the command-line URL only: another URL opens in mode 1.
	h.m.issues = map[string]*gh.Issue{}
	h.send(key("tab"))
	h.m.input.SetValue(issueURL)
	h.send(key("enter"))
	if h.m.mode != Issue || f.llmHits != 1 {
		t.Errorf("mode %v, hits %d", h.m.mode, f.llmHits)
	}
}

func TestTriageStartsAsynchronouslyAndCanBeCanceled(t *testing.T) {
	f := newFake(t)
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Drain the POST so the HTTP/1 server watches the connection for EOF.
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(canceled)
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	cfg := f.llmConfig
	cfg.BaseURL = server.URL
	h := newHarness(t, f, Options{Ref: ref()}, cfg)
	h.start()

	_, cmd := h.m.update(key("2"))
	if h.m.View().ProgramStatus.State != tea.ProgramStateWorking {
		t.Fatal("working status must be available before the provider responds")
	}
	request := cmd().(tea.BatchMsg)[0]
	result := make(chan tea.Msg, 1)
	go func() { result <- request() }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not receive a request")
	}
	h.send(key("1"))
	if h.m.mode != Issue {
		t.Fatal("could not switch modes during the request")
	}
	h.send(key("q"))
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("quitting did not cancel the provider request")
	}
	select {
	case msg := <-result:
		h.send(msg)
	case <-time.After(3 * time.Second):
		t.Fatal("provider command did not finish after cancellation")
	}
	if s := h.m.View().ProgramStatus; s.State != tea.ProgramStateIdle || s.Message != "Interrupted" {
		t.Fatalf("stale provider response changed status: %+v", s)
	}
}

func TestRerunReloadsConfig(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref(), Reload: func() (config.Config, error) {
		return config.Config{LLM: f.llmConfig}, nil
	}}, config.LLM{})
	h.start()
	h.send(key("2"))
	if h.m.triageState != triageBlocked {
		t.Fatal("triage should start unconfigured")
	}
	h.send(key("r"))
	if h.m.triageState != triageDone || f.llmHits != 1 {
		t.Fatal("rerun did not use the reloaded config")
	}
}

func TestTriageStreamingAndFailures(t *testing.T) {
	t.Run("text renders while it streams", func(t *testing.T) {
		f := newFake(t)
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		h.m.triageState, h.m.mode = triageRunning, Triage
		for _, ev := range []llm.Event{{Text: "## Sum"}, {Text: "mary\n\n- **Problem:** x"}} {
			var cmd tea.Cmd
			h.m, cmd = h.m.update(streamMsg{id: h.m.workID, Event: ev}) // not pumped: waitStream would block
			if cmd == nil {
				t.Fatal("no command asked for the next event")
			}
		}
		if text := h.text(); !strings.Contains(text, "Summary") || !strings.Contains(text, "Problem: x") {
			t.Errorf("partial report not on screen:\n%s", text)
		}
		h.m, _ = h.m.update(streamMsg{id: h.m.workID, Event: llm.Event{Done: true}})
		if h.m.triageState != triageDone || h.m.triages[issueURL].text != "## Summary\n\n- **Problem:** x" {
			t.Errorf("state %v", h.m.triageState)
		}
	})

	t.Run("empty answer", func(t *testing.T) {
		f := newFake(t)
		f.llmText = "  "
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		h.send(key("2"))
		if h.m.triageState != triageFailed || !strings.Contains(h.m.triageMsg, "empty report") {
			t.Errorf("state %v, msg %q", h.m.triageState, h.m.triageMsg)
		}
	})

	t.Run("rejected key blocks on the user with auth failure hint", func(t *testing.T) {
		f := newFake(t)
		f.llmStatus = 401
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		h.send(key("2"))
		s := h.m.View().ProgramStatus
		text := h.text()
		if h.m.triageState != triageBlocked || s.State != tea.ProgramStateBlocked || s.Kind != tea.ProgramStatusKindAuth ||
			!strings.Contains(s.Message, "authentication failed") || !strings.Contains(s.Message, "401") {
			t.Errorf("state %v, status %+v", h.m.triageState, s)
		}
		if !strings.Contains(text, "authentication failed") || strings.Contains(text, "is not configured") {
			t.Errorf("401 should show auth failure hint, not unconfigured:\n%s", text)
		}
	})

	t.Run("server error fails", func(t *testing.T) {
		f := newFake(t)
		f.llmStatus = 500
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		h.send(key("2"))
		s := h.m.View().ProgramStatus
		if h.m.triageState != triageFailed || s.State != tea.ProgramStateError || !strings.Contains(h.text(), "Triage failed") {
			t.Errorf("state %v, status %+v", h.m.triageState, s)
		}
	})

	t.Run("unconfigured", func(t *testing.T) {
		f := newFake(t)
		h := newHarness(t, f, Options{Ref: ref()}, config.LLM{})
		h.start()
		h.send(key("2"))
		s := h.m.View().ProgramStatus
		text := h.text()
		if h.m.triageState != triageBlocked || f.llmHits != 0 || s.State != tea.ProgramStateBlocked || s.Kind != tea.ProgramStatusKindAuth ||
			!strings.Contains(text, "not configured") || !strings.Contains(text, "config.toml") || !strings.Contains(text, "base_url") {
			t.Errorf("state %v, hits %d, status %+v\n%s", h.m.triageState, f.llmHits, s, text)
		}
		// Leaving mode 2 is back to plain viewing.
		h.send(key("1"))
		if s := h.m.View().ProgramStatus; s.State != tea.ProgramStateIdle {
			t.Errorf("status in mode 1: %+v", s)
		}
	})
}

func TestLinksKeysAndClicks(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
	h.start()

	if strings.Contains(h.m.View().Content, "\x1b[7m") {
		t.Fatal("something is highlighted before any link is selected")
	}
	h.send(key("n"))
	if h.m.sel != 0 || !strings.Contains(h.text(), docsURL) {
		t.Fatalf("sel %d; footer lacks the link URL:\n%s", h.m.sel, h.text())
	}
	if frame := h.m.View().Content; !strings.Contains(frame, "\x1b[7m") {
		t.Errorf("selected link is not highlighted in the frame: %q", frame)
	}
	h.send(key("o"))
	h.send(key("n"))
	h.send(key("enter"))
	if got := strings.Join(h.opened, " "); got != docsURL+" "+prURL {
		t.Fatalf("opened %q", got)
	}
	h.send(key("p")) // back to the first
	h.send(key("n"))
	h.send(key("n"))
	h.send(key("n")) // wraps around to the first
	if h.m.sel != 0 {
		t.Errorf("wrap-around: sel %d", h.m.sel)
	}
	h.send(key("esc"))
	if h.m.sel != -1 || strings.Contains(h.m.View().Content, "\x1b[7m") {
		t.Errorf("esc did not clear the selection: %d", h.m.sel)
	}
	h.send(key("o"))
	if len(h.opened) != 2 {
		t.Errorf("o with nothing selected opened something: %q", h.opened)
	}

	h.send(key("y"))
	if len(h.copied) != 1 || h.copied[0] != issueURL || !strings.Contains(h.text(), "Copied issue URL") {
		t.Errorf("copied %q", h.copied)
	}

	// Clicks: on a link opens it, elsewhere only moves focus.
	h.m.inputFocus = true
	l := h.links()[1]
	h.send(tea.MouseClickMsg(tea.Mouse{Button: tea.MouseLeft, X: l.Col + 1, Y: inputH + tabsH + l.Row}))
	if h.m.inputFocus || len(h.opened) != 3 || h.opened[2] != prURL {
		t.Errorf("focus %v, opened %q (link %+v)", h.m.inputFocus, h.opened, l)
	}
	h.send(tea.MouseClickMsg(tea.Mouse{Button: tea.MouseLeft, X: 1, Y: inputH + tabsH + 1}))
	if len(h.opened) != 3 {
		t.Errorf("a click on empty space opened %q", h.opened)
	}
	h.send(key("m"))
	if h.m.mouse || h.m.View().MouseMode != tea.MouseModeNone || !strings.Contains(h.text(), "mouse:off") {
		t.Errorf("mouse not released")
	}
	h.send(tea.MouseClickMsg(tea.Mouse{Button: tea.MouseLeft, X: l.Col + 1, Y: inputH + tabsH + l.Row}))
	if len(h.opened) != 3 {
		t.Errorf("click handled with the mouse released: %q", h.opened)
	}
	h.send(key("m"))
	if !h.m.mouse {
		t.Error("mouse not re-enabled")
	}

	// Footer shows transient toasts even while a link is selected, and stale
	// toast timers do not clear a newer toast.
	h.send(key("n"))
	if h.m.sel < 0 {
		t.Fatal("expected a selected link")
	}
	h.send(key("y"))
	if text := h.text(); !strings.Contains(text, "Copied issue URL") {
		t.Errorf("toast hidden behind selected link:\n%s", text)
	}
	firstID := h.m.toastID
	h.send(openedMsg{err: fmt.Errorf("no browser")})
	if text := h.text(); !strings.Contains(text, "Could not open the link: no browser") {
		t.Errorf("open error toast hidden:\n%s", text)
	}
	h.send(toastMsg{id: firstID}) // stale timer from earlier toast
	if h.m.toast == "" {
		t.Error("stale toast timer cleared newer toast")
	}
	h.send(toastMsg{id: h.m.toastID})
	if h.m.toast != "" {
		t.Error("current toast timer did not clear toast")
	}

	// Resizing keeps the same logical link selected even when wrapping changes segment counts.
	h.send(key("n"))
	wantURL := h.links()[h.m.sel].URL
	h.send(tea.WindowSizeMsg{Width: 40, Height: 24})
	h.m.View()
	if h.m.sel < 0 || h.links()[h.m.sel].URL != wantURL {
		t.Errorf("selection drifted on narrow resize: sel=%d links=%+v want=%s", h.m.sel, h.links(), wantURL)
	}
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	h.m.View()
	if h.m.sel < 0 || h.links()[h.m.sel].URL != wantURL {
		t.Errorf("selection drifted on wide resize: sel=%d links=%+v want=%s", h.m.sel, h.links(), wantURL)
	}

	// Formatted link with multiple spans on one row highlights every span and advances in one step.
	fFmt := newFake(t)
	fFmt.body = "See [**bold** and plain](" + docsURL + ") then [next](" + prURL + ")."
	hFmt := newHarness(t, fFmt, Options{Ref: ref()}, fFmt.llmConfig)
	hFmt.start()
	hFmt.send(key("n"))
	frame := hFmt.m.View().Content
	if strings.Count(frame, "\x1b[7m") < 2 {
		t.Errorf("expected all spans of formatted link to be highlighted, got:\n%q", frame)
	}
	hFmt.send(key("n"))
	if got := hFmt.links()[hFmt.m.sel].URL; got != prURL {
		t.Errorf("n did not skip past all spans of formatted link: got %s, want %s", got, prURL)
	}
}

func TestScrolling(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
	h.send(tea.WindowSizeMsg{Width: 40, Height: 12}) // the smallest usable terminal: 7 viewport rows
	h.pump(h.m.Init())
	h.m.View() // lays the document out
	v := &h.m.views[Issue]
	if v.max == 0 {
		t.Fatalf("document should scroll: %d rows", len(v.doc.Rows))
	}
	h.send(key("j"))
	h.send(key("down"))
	if v.target != 2 || v.pos != 0 {
		t.Fatalf("target %v, pos %v", v.target, v.pos)
	}
	for range 3 {
		h.send(tickMsg{}) // one line per tick
	}
	if v.pos != 2 {
		t.Errorf("pos %v after three ticks", v.pos)
	}
	if label := h.m.scrollLabel(); label == "all" || label == "0%" {
		t.Errorf("scroll label %q at pos %v of %v", label, v.pos, v.max)
	}
	h.send(key("k"))
	h.send(tickMsg{})
	if v.pos != 1 {
		t.Errorf("k should scroll up one row, got %v", v.pos)
	}
	h.send(key("up"))
	h.send(tickMsg{})
	if v.pos != 0 {
		t.Errorf("up arrow should still scroll up, got %v", v.pos)
	}
	h.send(key("G"))
	for range int(v.max) + 2 {
		h.send(tickMsg{})
	}
	if v.pos != v.max {
		t.Errorf("G: pos %v, max %v", v.pos, v.max)
	}
	h.send(key("g"))
	for range int(v.max) { // still one line per tick, even for a long way
		h.send(tickMsg{})
	}
	if v.target != 0 || v.pos != 0 {
		t.Errorf("g: target %v pos %v", v.target, v.pos)
	}
	h.send(key("pgdown"))
	if v.target != 5 { // viewport height 7 minus 2
		t.Errorf("pgdown target %v", v.target)
	}
	h.send(tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelUp}))
	if v.target != 2 { // one wheel tick is three lines
		t.Errorf("wheel up target %v", v.target)
	}
	h.send(tea.MouseWheelMsg(tea.Mouse{Button: tea.MouseWheelDown}))
	for range 5 {
		h.send(tickMsg{})
	}
	if v.target != 5 || v.pos != 5 {
		t.Errorf("wheel down: target %v pos %v", v.target, v.pos)
	}

	// Scroll positions are per mode: scrolling the triage leaves mode 1 where it is.
	h.send(key("2"))
	for range 8 {
		h.send(key("j"))
	}
	tv := &h.m.views[Triage]
	if tv.target != min(8, tv.max) || tv.target == v.target {
		t.Fatalf("triage target %v (max %v)", tv.target, tv.max)
	}
	h.send(key("1"))
	if v.target != 5 || v.pos != 5 {
		t.Errorf("mode 1 position moved: pos %v target %v", v.pos, v.target)
	}

	// A different size relayouts and clamps; rows always fit the width.
	h.send(tea.WindowSizeMsg{Width: 100, Height: 14})
	h.m.View()
	if v.pos > v.max || v.target > v.max {
		t.Errorf("not clamped: pos %v target %v max %v", v.pos, v.target, v.max)
	}
	for i, row := range v.doc.Rows {
		if ansi.StringWidth(row) > 100 {
			t.Errorf("row %d is %d cells wide", i, ansi.StringWidth(row))
		}
	}
	if len(strings.Split(h.m.View().Content, "\n")) != 14 {
		t.Errorf("frame does not fill 14 rows")
	}

	// Below the minimum size the layout gives way to a notice.
	h.send(tea.WindowSizeMsg{Width: 20, Height: 5})
	if text := h.text(); !strings.Contains(text, "Terminal too small") || h.m.View().MouseMode != tea.MouseModeNone {
		t.Errorf("too-small notice missing: %q", text)
	}

	// Long jumps finish quickly with ease-out, and reversing direction rebases immediately.
	fLong := newFake(t)
	fLong.body = strings.Repeat("- Long line for scrolling benchmark.\n", 1200)
	hLong := newHarness(t, fLong, Options{Ref: ref()}, fLong.llmConfig)
	hLong.start()
	hLong.m.View()
	lv := &hLong.m.views[Issue]
	if lv.max < 1000 {
		t.Fatalf("expected long doc, got max=%v", lv.max)
	}
	hLong.send(key("G"))
	ticks := 0
	for lv.pos != lv.max && ticks < 60 {
		hLong.send(tickMsg{})
		ticks++
	}
	if lv.pos != lv.max {
		t.Fatalf("G did not finish within 60 ticks: pos=%v max=%v", lv.pos, lv.max)
	}
	hLong.send(key("g"))
	hLong.send(tickMsg{}) // mid-flight upward jump
	mid := lv.pos
	hLong.send(key("j")) // reverse downward
	if lv.target <= mid {
		t.Errorf("reversing direction during long jump did not rebase from pos: pos=%v target=%v", mid, lv.target)
	}
}

func TestFetchErrorsAndQuit(t *testing.T) {
	t.Run("rate limit is a credential wait", func(t *testing.T) {
		f := newFake(t)
		f.ghStatus = 403
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		s := h.m.View().ProgramStatus
		if h.m.cur != nil || h.m.loading || s.State != tea.ProgramStateBlocked || s.Kind != tea.ProgramStatusKindAuth ||
			!strings.Contains(s.Message, "rate limit") || !strings.Contains(s.Message, "GITHUB_TOKEN") {
			t.Fatalf("cur %v, status %+v", h.m.cur, s)
		}
		if text := h.text(); !strings.Contains(text, "Could not load o/r#1") || !strings.Contains(text, "rate limit") {
			t.Errorf("screen:\n%s", text)
		}
		if h.m.View().ProgramResume != nil {
			t.Error("resume reported without an issue")
		}
	})

	t.Run("github 401 is a credential wait and authenticated rate limit is error", func(t *testing.T) {
		f := newFake(t)
		f.ghStatus = 401
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		s := h.m.View().ProgramStatus
		if s.State != tea.ProgramStateBlocked || s.Kind != tea.ProgramStatusKindAuth || !strings.Contains(h.text(), "gh auth login") {
			t.Fatalf("401 status %+v\n%s", s, h.text())
		}

		f2 := newFake(t)
		f2.ghClient.Token = "tok"
		f2.ghStatus = 403
		h2 := newHarness(t, f2, Options{Ref: ref()}, f2.llmConfig)
		h2.start()
		if s2 := h2.m.View().ProgramStatus; s2.State != tea.ProgramStateError {
			t.Fatalf("authenticated rate limit should report error, got %+v", s2)
		}
	})

	t.Run("OSC 7501 status message is capped at 2048 valid UTF-8 bytes", func(t *testing.T) {
		f := newFake(t)
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.m.fetchErr = &gh.Error{StatusCode: 500, Message: strings.Repeat("中", 1000)}
		s := h.m.View().ProgramStatus
		if len(s.Message) > maxStatusMessageBytes || !utf8.ValidString(s.Message) || !strings.HasSuffix(s.Message, "…") {
			t.Fatalf("status message len=%d valid=%v", len(s.Message), utf8.ValidString(s.Message))
		}
	})

	t.Run("quit keeps the done record and clears the resume record", func(t *testing.T) {
		f := newFake(t)
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		h.send(key("2"))
		h.send(key("q"))
		if h.quits != 1 || !h.m.quitting {
			t.Fatalf("quits %d", h.quits)
		}
		v := h.m.View()
		if v.ProgramResume != nil {
			t.Errorf("resume still reported after quitting: %+v", v.ProgramResume)
		}
		if s := v.ProgramStatus; s.State != tea.ProgramStateDone {
			t.Errorf("done record replaced by %+v", s)
		}
	})

	t.Run("quit in mode 1 is idle", func(t *testing.T) {
		f := newFake(t)
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		h.send(key("ctrl+c"))
		if s := h.m.View().ProgramStatus; s.State != tea.ProgramStateIdle || h.m.View().ProgramResume != nil || h.quits != 1 {
			t.Errorf("status %+v", s)
		}
	})

	t.Run("quit while loading interrupts", func(t *testing.T) {
		f := newFake(t)
		f.gate, f.started = make(chan struct{}), make(chan struct{}, 1)
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
		// Run Init's commands the way Bubble Tea would: batches are expanded,
		// and each command runs in its own goroutine, so the fetch is in
		// flight while the test keeps talking to the model.
		msgs := make(chan tea.Msg, 8)
		var launch func(tea.Cmd)
		launch = func(c tea.Cmd) {
			go func() {
				msg := c()
				if b, ok := msg.(tea.BatchMsg); ok {
					for _, sub := range b {
						launch(sub)
					}
				} else if msg != nil {
					msgs <- msg
				}
			}()
		}
		for _, c := range h.m.Init()().(tea.BatchMsg) {
			launch(c)
		}
		<-f.started // the request is in flight
		if s := h.m.View().ProgramStatus; s.State != tea.ProgramStateWorking || !s.HasProgress || s.Progress != 0 {
			t.Errorf("while loading: %+v", s)
		}
		h.send(key("q"))
		v := h.m.View()
		if v.ProgramStatus.State != tea.ProgramStateIdle || v.ProgramStatus.Message != "Interrupted" || v.ProgramResume != nil {
			t.Errorf("after quit: %+v resume %+v", v.ProgramStatus, v.ProgramResume)
		}
		close(f.gate)
		for range 2 {
			if msg := <-msgs; msg != nil {
				h.send(msg) // the late answer must not bring the issue back
			}
		}
		if h.m.cur != nil || h.m.View().ProgramResume != nil {
			t.Errorf("late response was applied")
		}
	})

	t.Run("mode 2 during loading shows progress and fetch errors, and failed reload clears stale triage", func(t *testing.T) {
		f := newFake(t)
		h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
		h.start()
		// Run triage on issue #1 so triage state is populated.
		h.send(key("2"))
		if h.m.triageState != triageDone || h.m.triageText == "" {
			t.Fatalf("expected finished triage, got state=%v", h.m.triageState)
		}
		// Start loading a second issue that fails; switch to Mode 2 while loading.
		f.ghStatus = 404
		h.m.input.SetValue("https://github.com/o/r/issues/2")
		h.m.focusInput(true)
		_, cmd := h.m.update(key("enter"))
		if h.m.triageState != triageNotRun || h.m.triageText != "" || h.m.curKey != "" {
			t.Fatalf("stale triage state survived new load: state=%v key=%q", h.m.triageState, h.m.curKey)
		}
		h.send(key("2"))
		if text := h.text(); !strings.Contains(text, "Fetching o/r#2") {
			t.Errorf("mode 2 while loading should show Fetching, got:\n%s", text)
		}
		h.pump(cmd)
		if h.m.mode != Issue || !strings.Contains(h.text(), "Could not load o/r#2") {
			t.Errorf("failed fetch while in mode 2 should surface error in mode 1 (mode=%v):\n%s", h.m.mode, h.text())
		}
		h.send(key("2"))
		if text := h.text(); !strings.Contains(text, "Could not load o/r#2") {
			t.Errorf("mode 2 after failed fetch should still show error:\n%s", text)
		}
	})
}

func TestPartialHistoryReporting(t *testing.T) {
	t0 := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	makeIssue := func(num int, commentsTrunc, timelineTrunc bool, comments int) *gh.Issue {
		u := fmt.Sprintf("https://github.com/o/r/issues/%d", num)
		iss := &gh.Issue{
			Ref:               gh.Ref{Owner: "o", Repo: "r", Number: num},
			Title:             fmt.Sprintf("Issue %d", num),
			State:             "open",
			Author:            "alice",
			CreatedAt:         t0,
			Body:              "Body text",
			URL:               u,
			CommentsTruncated: commentsTrunc,
			TimelineTruncated: timelineTrunc,
			Timeline:          []gh.Event{{Kind: "labeled", Actor: "carol", At: t0, Label: "bug"}},
		}
		for i := range comments {
			iss.Comments = append(iss.Comments, gh.Comment{
				Author:    fmt.Sprintf("u%02d", i),
				CreatedAt: t0.Add(time.Duration(i) * time.Minute),
				Body:      strings.Repeat("x", 3000),
				URL:       fmt.Sprintf("%s#issuecomment-%d", u, i),
			})
		}
		return iss
	}

	cases := []struct {
		name          string
		commentsTrunc bool
		timelineTrunc bool
		wantNotice    string
		unwanted      []string
		wantMeta      string
		unwantedMeta  string
	}{
		{
			name:     "complete data shows no partial notice",
			wantMeta: "1 comment",
			unwanted: []string{"Partial GitHub history", "not fetched", "(partial)", "Prompt trimmed"},
		},
		{
			name:          "comments truncated only",
			commentsTrunc: true,
			wantNotice:    "Partial GitHub history: later comments were not fetched",
			unwanted:      []string{"timeline events"},
			wantMeta:      "1+ comments (partial)",
			unwantedMeta:  "· 1 comment",
		},
		{
			name:          "timeline truncated only",
			timelineTrunc: true,
			wantNotice:    "Partial GitHub history: later timeline events were not fetched",
			unwanted:      []string{"later comments"},
			wantMeta:      "1 comment",
			unwantedMeta:  "1+ comments",
		},
		{
			name:          "both comments and timeline truncated",
			commentsTrunc: true,
			timelineTrunc: true,
			wantNotice:    "Partial GitHub history: later comments and timeline events were not fetched",
			wantMeta:      "1+ comments (partial)",
			unwantedMeta:  "· 1 comment",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			h := newHarness(t, f, Options{}, f.llmConfig)
			h.send(tea.WindowSizeMsg{Width: 100, Height: 24})
			h.m.focusInput(false)
			iss1 := makeIssue(1, tc.commentsTrunc, tc.timelineTrunc, 1)
			iss1.Comments[0].Body = "short comment"
			iss2 := makeIssue(2, false, false, 0)
			h.m.issues[cacheKey(iss1.URL)] = iss1
			h.m.issues[cacheKey(iss2.URL)] = iss2

			// Load issue 1 from cache and check Issue View.
			h.pump(h.m.load(iss1.Ref, false))
			issueText := h.text()
			if tc.wantMeta != "" && !strings.Contains(issueText, tc.wantMeta) {
				t.Errorf("Issue View lacks %q:\n%s", tc.wantMeta, issueText)
			}
			if tc.unwantedMeta != "" && strings.Contains(issueText, tc.unwantedMeta) {
				t.Errorf("Issue View showed full count %q:\n%s", tc.unwantedMeta, issueText)
			}
			if tc.wantNotice != "" && !strings.Contains(issueText, tc.wantNotice) {
				t.Errorf("Issue View lacks notice %q:\n%s", tc.wantNotice, issueText)
			}
			for _, u := range tc.unwanted {
				if strings.Contains(issueText, u) {
					t.Errorf("Issue View unexpectedly contains %q:\n%s", u, issueText)
				}
			}

			// Enter AI Triage and check fresh triage view.
			h.send(key("2"))
			if h.m.triageState != triageDone {
				t.Fatalf("triageState = %v", h.m.triageState)
			}
			triageText := h.text()
			if strings.Contains(triageText, "Prompt trimmed") {
				t.Errorf("AI Triage reports trimming for a short thread:\n%s", triageText)
			}
			if tc.wantNotice != "" && !strings.Contains(triageText, tc.wantNotice) {
				t.Errorf("AI Triage lacks notice %q:\n%s", tc.wantNotice, triageText)
			}
			for _, u := range tc.unwanted {
				if strings.Contains(triageText, u) {
					t.Errorf("AI Triage unexpectedly contains %q:\n%s", u, triageText)
				}
			}

			// Switch to issue 2 and back to issue 1 to verify cached triage preserves notices.
			h.pump(h.m.load(iss2.Ref, false))
			h.pump(h.m.load(iss1.Ref, false))
			h.send(key("2"))
			if f.llmHits != 1 {
				t.Fatalf("cached triage was not reused: llmHits=%d", f.llmHits)
			}
			cachedText := h.text()
			if tc.wantNotice != "" && !strings.Contains(cachedText, tc.wantNotice) {
				t.Errorf("cached AI Triage lacks notice %q:\n%s", tc.wantNotice, cachedText)
			}
			for _, u := range tc.unwanted {
				if strings.Contains(cachedText, u) {
					t.Errorf("cached AI Triage unexpectedly contains %q:\n%s", u, cachedText)
				}
			}
		})
	}

	t.Run("cached triage preserves both partial history and prompt trimming notices", func(t *testing.T) {
		f := newFake(t)
		h := newHarness(t, f, Options{}, f.llmConfig)
		h.send(tea.WindowSizeMsg{Width: 100, Height: 24})
		h.m.focusInput(false)
		iss1 := makeIssue(1, true, false, 40)
		iss2 := makeIssue(2, false, false, 0)
		h.m.issues[cacheKey(iss1.URL)] = iss1
		h.m.issues[cacheKey(iss2.URL)] = iss2

		h.pump(h.m.load(iss1.Ref, false))
		h.send(key("2"))
		if h.m.prompt.Omitted == 0 {
			t.Fatal("expected prompt comments to be omitted")
		}
		wantTrim := fmt.Sprintf("Prompt trimmed: based on %d of 40 fetched comments", 40-h.m.prompt.Omitted)
		for _, want := range []string{
			"Partial GitHub history: later comments were not fetched",
			wantTrim,
		} {
			if !strings.Contains(h.text(), want) {
				t.Errorf("fresh triage lacks %q:\n%s", want, h.text())
			}
		}
		if strings.Contains(h.text(), "events omitted") {
			t.Errorf("comment trimming alone reported the timeline:\n%s", h.text())
		}

		// Switch away and back; cached triage must keep both notices.
		h.pump(h.m.load(iss2.Ref, false))
		h.pump(h.m.load(iss1.Ref, false))
		h.send(key("2"))
		if f.llmHits != 1 {
			t.Fatalf("expected cached triage, got llmHits=%d", f.llmHits)
		}
		for _, want := range []string{
			"Partial GitHub history: later comments were not fetched",
			wantTrim,
		} {
			if !strings.Contains(h.text(), want) {
				t.Errorf("cached triage lacks %q:\n%s", want, h.text())
			}
		}
		if strings.Contains(h.text(), "events omitted") {
			t.Errorf("cached comment trimming alone reported the timeline:\n%s", h.text())
		}
	})
}

func TestTimelineTrimReporting(t *testing.T) {
	t0 := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		name    string
		events  int
		partial bool
		want    string // the trimming line, "" when the timeline is not trimmed
	}{
		{"131 events are trimmed to 100", 131, false, "Prompt trimmed: based on 100 of 131 timeline events (middle events omitted)."},
		{"a partial history names the fetched count", 131, true, "Prompt trimmed: based on 100 of 131 fetched timeline events (middle events omitted)."},
		{"100 events are not trimmed", 100, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			h := newHarness(t, f, Options{}, f.llmConfig)
			h.send(tea.WindowSizeMsg{Width: 100, Height: 24})
			h.m.focusInput(false)
			make := func(num int) *gh.Issue {
				iss := &gh.Issue{
					Ref: gh.Ref{Owner: "o", Repo: "r", Number: num}, Title: "Issue", State: "open", Author: "alice",
					CreatedAt: t0, Body: "Body text", URL: fmt.Sprintf("https://github.com/o/r/issues/%d", num),
					TimelineTruncated: tc.partial,
					Comments:          []gh.Comment{{Author: "bob", CreatedAt: t0, Body: "short comment"}},
				}
				for range tc.events {
					iss.Timeline = append(iss.Timeline, gh.Event{Kind: "closed", Actor: "z", At: t0})
				}
				return iss
			}
			iss, other := make(1), make(2)
			other.Timeline, other.TimelineTruncated = nil, false
			h.m.issues[cacheKey(iss.URL)], h.m.issues[cacheKey(other.URL)] = iss, other

			h.pump(h.m.load(iss.Ref, false))
			if strings.Contains(h.text(), "Prompt trimmed") {
				t.Errorf("Issue View reports prompt trimming:\n%s", h.text())
			}
			h.send(key("2"))
			text := h.text()
			switch {
			case tc.want != "" && !strings.Contains(text, tc.want):
				t.Errorf("fresh triage lacks %q:\n%s", tc.want, text)
			case tc.want == "" && strings.Contains(text, "Prompt trimmed"):
				t.Errorf("triage reports trimming:\n%s", text)
			}
			if strings.Contains(text, "comments omitted") {
				t.Errorf("triage misreports comment trimming:\n%s", text)
			}
			if partial := strings.Contains(text, "Partial GitHub history: later timeline events were not fetched"); partial != tc.partial {
				t.Errorf("partial notice shown = %v, want %v:\n%s", partial, tc.partial, text)
			}

			// Switch away and back: the cached triage keeps the notice without a new request.
			h.pump(h.m.load(other.Ref, false))
			h.pump(h.m.load(iss.Ref, false))
			h.send(key("2"))
			if f.llmHits != 1 || !strings.Contains(h.text(), tc.want) {
				t.Errorf("cached triage lacks %q (llmHits=%d):\n%s", tc.want, f.llmHits, h.text())
			}
		})
	}
}

// keyed feeds a program keystrokes the way a person would: each step's
// keys, after its own pause.
type keyed struct {
	steps []step
	next  int
}

type step struct {
	after time.Duration
	keys  string
}

func (k *keyed) Read(p []byte) (int, error) {
	if k.next >= len(k.steps) {
		return 0, io.EOF
	}
	time.Sleep(k.steps[k.next].after)
	k.next++
	return strings.NewReader(k.steps[k.next-1].keys).Read(p)
}

// TestProgramOutput runs a real Bubble Tea program and checks the escape
// sequences it writes: the OSC 7501 lifecycle, the OSC 7577 resume record and
// its clearing on quit, OSC 8 links, and the OSC 52 clipboard write.
func TestProgramOutput(t *testing.T) {
	f := newFake(t)
	h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
	h.m.copy = tea.SetClipboard // the harness records copies; this test wants the real OSC 52 write
	var out bytes.Buffer
	p := tea.NewProgram(h.m,
		// "y" copies the issue URL once the issue is on screen; "q" quits after.
		tea.WithInput(&keyed{steps: []step{{700 * time.Millisecond, "y"}, {700 * time.Millisecond, "q"}}}),
		tea.WithOutput(&out),
		tea.WithoutSignalHandler(),
		tea.WithWindowSize(80, 24),
		tea.WithColorProfile(colorprofile.TrueColor), // a plain buffer has no terminal to detect
		tea.WithEnvironment([]string{"OSC7577_TOKEN=dummy-token-replace-me", "TERM=xterm-256color", "PATH=/usr/bin:/bin", "HOME=" + t.TempDir()}),
	)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	checks := map[string]string{
		"alt screen":             "\x1b[?1049h",
		"issue title":            "Fails on start",
		"OSC 8 link":             "\x1b]8;",
		"link target":            docsURL,
		"status with app id":     "\x1b]7501;state=idle:app=gh-triage:msg=" + base64.StdEncoding.EncodeToString([]byte("Viewing o/r#1")) + "\x07",
		"resume record":          ":argv=",
		"resume record cleared":  ":clear=1:mac=",
		"window title":           "\x1b]2;o/r#1 · gh-triage\x07",
		"mouse capture enabled":  "\x1b[?1002h",
		"mouse capture released": "\x1b[?1002l",
		// OSC 52: the clipboard write that also works on a remote Rex server.
		"OSC 52 copy of the issue URL": "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(issueURL)),
	}
	for name, want := range checks {
		if !strings.Contains(got, want) {
			t.Errorf("%s: output lacks %q", name, want)
		}
	}
	if strings.Contains(got, "\x1b]7501;state=clear") {
		t.Error("status was cleared on exit; done/error/idle records must be left for the terminal")
	}
	if strings.Contains(got, "javascript:") {
		t.Error("a non-web link reached the terminal as a hyperlink")
	}
	// What the terminal ends up showing, with the issue on screen.
	final := screen(got)
	for _, want := range []string{"Fails on start", "docs", "pull/7", "@bob", "Repro: run make", "mouse:on"} {
		if !strings.Contains(final, want) {
			t.Errorf("final screen lacks %q:\n%s", want, final)
		}
	}
	for _, unwanted := range []string{"javascript:", "\x1b", "[1m", "https://docs.example/start"} { // styling resolved; link URL hidden
		if strings.Contains(final, unwanted) {
			t.Errorf("final screen shows %q:\n%s", unwanted, final)
		}
	}
}

// TestProgramTimers runs a real program on real timers. It guards against
// building a tea.Tick command once and reusing it: such a command fires one
// time and then waits forever, which once left the scroll animation stuck
// after a single row and the "Copied" toast on screen for good.
func TestProgramTimers(t *testing.T) {
	f := newFake(t)
	f.body = strings.Repeat("A line of text that is long enough to wrap.\n", 80)
	h := newHarness(t, f, Options{Ref: ref()}, f.llmConfig)
	after = tea.Tick // the real timers: that is the point of this test
	h.m.copy = func(string) tea.Cmd { return nil }
	var out bytes.Buffer
	_, err := tea.NewProgram(h.m,
		tea.WithInput(&keyed{steps: []step{
			{700 * time.Millisecond, "G"}, // scroll to the bottom: ~100 rows at 60 rows a second
			{400 * time.Millisecond, "y"}, // shows the toast for two seconds
			{3 * time.Second, "q"},
		}}),
		tea.WithOutput(&out),
		tea.WithoutSignalHandler(),
		tea.WithWindowSize(80, 24),
		tea.WithColorProfile(colorprofile.TrueColor),
		tea.WithEnvironment([]string{"TERM=xterm-256color", "PATH=/usr/bin:/bin", "HOME=" + t.TempDir()}),
	).Run()
	if err != nil {
		t.Fatal(err)
	}
	raw := out.String()
	if !strings.Contains(raw, "Copied issue URL") {
		t.Fatalf("the toast was never shown:\n%s", tail(raw, 300))
	}
	final := screen(raw)
	for _, want := range []string{"100%", "mouse:on", "1/2 mode"} {
		if !strings.Contains(final, want) {
			t.Errorf("final screen lacks %q:\n%s", want, final)
		}
	}
	if strings.Contains(final, "Copied") {
		t.Errorf("the toast was never cleared:\n%s", final)
	}
}

// screen is what an 80×24 terminal shows at the end of raw: the last frame
// of the program, before the exit sequence that leaves the alternate screen.
// The renderer patches only the cells that changed, so this cannot be read
// off the raw stream.
func screen(raw string) string {
	if i := strings.LastIndex(raw, "\x1b[?1049l"); i >= 0 {
		raw = raw[:i]
	}
	vt := vt10x.New(vt10x.WithSize(80, 24))
	if _, err := vt.Write([]byte(raw)); err != nil {
		panic(err)
	}
	return vt.String()
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
