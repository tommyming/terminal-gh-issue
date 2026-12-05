package app

import (
	"errors"
	"net/http"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/tommyming/terminal-gh-issue/internal/gh"
)

const maxStatusMessageBytes = 2048

// status is the OSC 7501 Program Status report for the current state. The
// terminal decides how to show it: a tab indicator, a session-picker dot, …
//
// Each report replaces the previous one, so the state follows what is true
// now. In particular nothing is cleared on quit: a done or error record is
// meant to outlive the program so the user finds it.
func (m *Model) status() *tea.ProgramStatus {
	s := &tea.ProgramStatus{App: appName}
	cur := m.reqShort
	if m.cur != nil {
		cur = m.cur.Ref.Short()
	}
	var ghErr *gh.Error
	switch {
	case m.quitting && m.interrupted:
		// Interrupted work reports idle so no spinner is left behind.
		s.State, s.Message = tea.ProgramStateIdle, "Interrupted"
	case m.loading:
		s.State, s.Message = tea.ProgramStateWorking, "Fetching "+cur
		s.HasProgress, s.Progress = true, int(m.fetchDone.Load())*100/3
	case errors.As(m.fetchErr, &ghErr) && ((ghErr.RateLimit != nil && !ghErr.RateLimit.Authenticated) || ghErr.StatusCode == http.StatusUnauthorized):
		// Fixable by the user: adding or fixing GITHUB_TOKEN / gh auth.
		s.State, s.Kind, s.Message = tea.ProgramStateBlocked, tea.ProgramStatusKindAuth, oneLine(m.fetchErr.Error())
	case m.fetchErr != nil:
		s.State, s.Message = tea.ProgramStateError, oneLine(m.fetchErr.Error())
	case m.triageState == triageRunning:
		s.State, s.Message = tea.ProgramStateWorking, "Analyzing "+cur+" with "+m.cfg.LLM.Model
	case m.mode == Triage && m.triageState == triageBlocked:
		prefix := "AI triage needs configuration: "
		if m.triageAuthErr {
			prefix = "AI triage authentication failed: "
		}
		s.State, s.Kind, s.Message = tea.ProgramStateBlocked, tea.ProgramStatusKindAuth, prefix+m.triageMsg
	case m.mode == Triage && m.triageState == triageFailed:
		s.State, s.Message = tea.ProgramStateError, m.triageMsg
	case m.triageState == triageDone && (m.mode == Triage || m.unseen):
		s.State, s.Message = tea.ProgramStateDone, "Triage ready for "+cur
	default:
		s.State = tea.ProgramStateIdle
		if m.cur == nil {
			s.Message = "Paste a GitHub issue URL"
		} else {
			s.Message = "Viewing " + cur
		}
	}
	s.Message = truncateBytes(s.Message, maxStatusMessageBytes)
	return s
}

// truncateBytes caps s to at most maxBytes valid UTF-8 bytes, appending "…"
// when shortened.
func truncateBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	const ellipsis = "…"
	if maxBytes <= len(ellipsis) {
		return ellipsis[:maxBytes]
	}
	limit := maxBytes - len(ellipsis)
	i := 0
	for i < len(s) {
		_, size := utf8.DecodeRuneInString(s[i:])
		if i+size > limit {
			break
		}
		i += size
	}
	return s[:i] + ellipsis
}

// resume is the OSC 7577 Program Resume report: the command that brings the
// viewer back on the same issue after the terminal restarts. It is nil once
// the user quits, which clears the record; if the terminal goes away instead,
// the last report stands and the viewer comes back.
func (m *Model) resume() *tea.ProgramResume {
	if m.cur == nil || m.quitting {
		return nil
	}
	mode := "raw"
	if m.mode == Triage && m.triageState != triageBlocked {
		mode = "ai" // triage results are not stored, so ask for them again
	}
	return &tea.ProgramResume{Args: []string{m.exe, "--mode=" + mode, m.curKey}, Dir: m.dir}
}

func (m *Model) windowTitle() string {
	if m.cur == nil {
		return appName
	}
	return m.cur.Ref.Short() + " · " + appName
}
