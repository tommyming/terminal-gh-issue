package app

import (
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/glamour/v2"
	glamouransi "charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tommyming/terminal-gh-issue/internal/config"
	"github.com/tommyming/terminal-gh-issue/internal/gh"
)

// Styles use mid-tone ANSI colors that read on light and dark backgrounds;
// only Markdown rendering switches theme.
var (
	styleTitle = lipgloss.NewStyle().Bold(true)
	styleMeta  = lipgloss.NewStyle().Faint(true)
	styleLabel = lipgloss.NewStyle().Foreground(lipgloss.Color("75"))
	styleEvent = lipgloss.NewStyle().Faint(true)
	styleError = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	styleWarn  = lipgloss.NewStyle().Foreground(lipgloss.Color("214"))
	styleTab   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	styleDim   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	styleAsk   = lipgloss.NewStyle().Foreground(lipgloss.Color("212"))
)

// markdown renders src as styled terminal text at most width cells wide.
// Links are OSC 8 hyperlinks whose text is shown and URL hidden, as on
// github.com.
func markdown(src string, width int, dark bool) string {
	src = stripControlEntities(gh.Sanitize(src))
	if strings.TrimSpace(src) == "" {
		return ""
	}
	theme := "dark"
	if !dark {
		theme = "light"
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(theme),
		glamour.WithWordWrap(max(width, 20)),
		glamour.WithHyperlinkMode(glamouransi.HyperlinkModeInline),
		glamour.WithEmoji(),
	)
	if err != nil {
		return gh.Sanitize(src)
	}
	defer r.Close()
	out, err := r.Render(src)
	if err != nil {
		return gh.Sanitize(src)
	}
	return sanitizeRendered(out)
}

var (
	numericEntity = regexp.MustCompile(`&#(?:[xX][0-9a-fA-F]+|[0-9]+);?`)
	sgrSeq        = regexp.MustCompile(`^\x1b\[[0-9;:]*m`)
)

// stripControlEntities removes HTML numeric character references that decode
// to C0/C1 control characters (other than tab and newline), so Markdown
// rendering (which calls html.UnescapeString) cannot reintroduce raw ESC or
// control bytes after gh.Sanitize ran.
func stripControlEntities(s string) string {
	return numericEntity.ReplaceAllStringFunc(s, func(m string) string {
		num := strings.TrimSuffix(m[2:], ";")
		base := 10
		if num[0] == 'x' || num[0] == 'X' {
			base = 16
			num = num[1:]
		}
		v, err := strconv.ParseUint(num, base, 32)
		if err != nil {
			return m
		}
		r := rune(v)
		if r == '\t' || r == '\n' {
			return m
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return ""
		}
		return m
	})
}

// sanitizeRendered keeps only SGR styling and well-formed OSC 8 hyperlinks
// from Glamour's output, stripping any other escape sequences or C0/C1
// control characters before Layout filters the hyperlinks.
func sanitizeRendered(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == 0x1b:
			rest := s[i:]
			if loc := sgrSeq.FindStringIndex(rest); loc != nil {
				b.WriteString(rest[:loc[1]])
				i += loc[1]
				continue
			}
			if loc := osc8.FindStringIndex(rest); loc != nil && loc[0] == 0 {
				b.WriteString(rest[:loc[1]])
				i += loc[1]
				continue
			}
			i += 1 + escapeSeqLen(s[i+1:])
			continue
		case r == utf8.RuneError && size == 1:
			b.WriteRune(utf8.RuneError)
		case r == '\n' || r == '\t',
			!(r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)):
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

func escapeSeqLen(s string) int {
	if s == "" {
		return 0
	}
	switch s[0] {
	case '[':
		for i := 1; i < len(s); i++ {
			if c := s[i]; c >= 0x40 && c <= 0x7e {
				return i + 1
			}
		}
		return len(s)
	case ']', 'P', 'X', '^', '_':
		for i := 1; i < len(s); i++ {
			switch s[i] {
			case 0x07:
				return i + 1
			case 0x1b:
				if i+1 < len(s) && s[i+1] == '\\' {
					return i + 2
				}
				return i
			}
		}
		return len(s)
	case '(', ')', '#', '%', '*', '+', '-', '.', '/':
		return min(2, len(s))
	}
	return min(1, len(s))
}

// httpOnly is the Mode 1 link rule: any http or https URL is clickable.
// Other schemes (mailto:, javascript:, file:, …) stay plain text.
func httpOnly(u string) bool {
	p, err := url.Parse(u)
	return err == nil && p.Hostname() != "" && p.User == nil &&
		(p.Scheme == "http" || p.Scheme == "https") &&
		strings.IndexFunc(u, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

var urlStartPattern = regexp.MustCompile(`(?i:https?)://`)

// knownURLs returns the Mode 2 link rule: a URL is clickable only if it
// occurs in the fetched issue. Everything the model writes is shaped by
// third-party text, so it cannot talk the user into opening a made-up link.
func knownURLs(iss *gh.Issue) func(string) bool {
	set := map[string]bool{}
	add := func(s string) {
		for _, u := range extractURLs(s) {
			set[normalizeURL(u)] = true
			if strings.Contains(u, "&amp;") {
				set[normalizeURL(strings.ReplaceAll(u, "&amp;", "&"))] = true
			}
		}
	}
	add(iss.Title)
	add(iss.Body)
	add(iss.URL)
	for _, c := range iss.Comments {
		add(c.Body)
		add(c.URL)
	}
	for _, e := range iss.Timeline {
		if e.Source != nil {
			add(e.Source.URL)
		}
	}
	return func(u string) bool { return httpOnly(u) && set[normalizeURL(u)] }
}

// extractURLs returns every http(s) URL occurring in s, separating Markdown
// link labels from destinations and preserving literal trailing characters
// while still trimming surrounding prose punctuation and matching Markdown
// emphasis delimiters.
func extractURLs(s string) []string {
	var out []string
	pos := 0
	for pos < len(s) {
		loc := urlStartPattern.FindStringIndex(s[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		end := scanURL(s, start)
		pos = end
		if end == start+loc[1] {
			continue
		}
		raw := s[start:end]
		if isLiteralURLContext(s, start, end) {
			out = append(out, raw)
			continue
		}
		if trimmed := trimURLContext(s, start, raw); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// scanURL advances from the start of an http(s):// URL until whitespace,
// disallowed delimiter characters, or an unmatched closing ')' or ']'.
func scanURL(s string, start int) int {
	parens, brackets := 0, 0
	for i := start; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return i
		}
		switch r {
		case '<', '>', '"', '\'', '`', '{', '}':
			return i
		case '(':
			parens++
		case ')':
			if parens == 0 {
				return i
			}
			parens--
		case '[':
			brackets++
		case ']':
			if brackets == 0 {
				return i
			}
			brackets--
		}
		i += size
	}
	return len(s)
}

// isLiteralURLContext reports whether s[start:end] is inside an explicit
// angle-bracket autolink (<...>) or Markdown link destination (](...)).
func isLiteralURLContext(s string, start, end int) bool {
	if start > 0 && s[start-1] == '<' && end < len(s) && s[end] == '>' {
		return true
	}
	k := start
	for k > 0 && (s[k-1] == ' ' || s[k-1] == '\t') {
		k--
	}
	return k >= 2 && s[k-2] == ']' && s[k-1] == '('
}

// trimURLContext removes trailing prose punctuation and matching Markdown
// emphasis markers from a bare URL without stripping literal trailing '~' or '*'.
func trimURLContext(s string, start int, u string) string {
	lineStart := strings.LastIndexByte(s[:start], '\n') + 1
	linePrefix := s[lineStart:start]
	for {
		v := strings.TrimRight(u, ".,;:!?")
		if trimmed, ok := trimMatchingEmphasis(linePrefix, v, '*'); ok {
			v = trimmed
		}
		if trimmed, ok := trimMatchingEmphasis(linePrefix, v, '~'); ok {
			v = trimmed
		}
		if v == u {
			return u
		}
		u = v
	}
}

// trimMatchingEmphasis strips a trailing run of ch ('*' or '~') from u only
// when linePrefix has an unclosed emphasis opener of the same run length.
func trimMatchingEmphasis(linePrefix, u string, ch byte) (string, bool) {
	n := 0
	for n < len(u) && u[len(u)-1-n] == ch {
		n++
	}
	if n == 0 {
		return u, false
	}
	depth := 0
	for i := 0; i < len(linePrefix); {
		if linePrefix[i] != ch {
			i++
			continue
		}
		j := i
		for j < len(linePrefix) && linePrefix[j] == ch {
			j++
		}
		if j-i == n {
			var prev rune
			if i > 0 {
				prev, _ = utf8.DecodeLastRuneInString(linePrefix[:i])
			}
			prevSpace := i == 0 || unicode.IsSpace(prev)
			// A run immediately before the URL is followed by 'h'/'H' (non-space).
			nextNonDelim := true
			if j < len(linePrefix) {
				next, _ := utf8.DecodeRuneInString(linePrefix[j:])
				nextNonDelim = !unicode.IsSpace(next) && !strings.ContainsRune(")].,;:", next)
			}
			canClose := !prevSpace
			canOpen := nextNonDelim && (prevSpace || strings.ContainsRune("([<\"'", prev))
			if depth > 0 && canClose {
				depth--
			} else if canOpen {
				depth++
			}
		}
		i = j
	}
	if depth > 0 {
		return u[:len(u)-n], true
	}
	return u, false
}

func normalizeURL(u string) string {
	if p, err := url.Parse(u); err == nil {
		p.Scheme = strings.ToLower(p.Scheme)
		p.Host = strings.ToLower(p.Host)
		return p.String()
	}
	return u
}

func when(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// oneLine collapses whitespace so a message fits a status line.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// rule is a faint horizontal line with a label, e.g. "── @alice · 2026-11-02 10:04 ────".
func rule(width int, label string) string {
	head := styleMeta.Render("── " + label + " ")
	return head + styleMeta.Render(strings.Repeat("─", max(width-ansi.StringWidth(head), 1)))
}

// link wraps text in an OSC 8 hyperlink when url may be opened.
func link(url, text string) string {
	if !httpOnly(url) {
		return text
	}
	return ansi.SetHyperlink(url) + text + ansi.ResetHyperlink()
}

// issueContent is the Mode 1 document before layout: header, body, then the
// comments with the timeline events interleaved.
func issueContent(iss *gh.Issue, width int, dark bool) string {
	var b strings.Builder
	for _, l := range header(iss) {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	b.WriteString("\n")
	if strings.TrimSpace(iss.Body) == "" {
		b.WriteString(styleMeta.Render("(no description)"))
	} else {
		b.WriteString(strings.TrimRight(markdown(iss.Body, width, dark), "\n"))
	}
	b.WriteString("\n\n")
	conversation(iss, width, dark, &b)
	return b.String()
}

func actorName(s string) string {
	if s == "" {
		return "ghost"
	}
	return s
}

func partialHistoryNotice(iss *gh.Issue) string {
	switch {
	case iss.CommentsTruncated && iss.TimelineTruncated:
		return "Partial GitHub history: later comments and timeline events were not fetched (page limit reached)."
	case iss.CommentsTruncated:
		return "Partial GitHub history: later comments were not fetched (page limit reached)."
	case iss.TimelineTruncated:
		return "Partial GitHub history: later timeline events were not fetched (page limit reached)."
	default:
		return ""
	}
}

func header(iss *gh.Issue) []string {
	state := iss.State
	if state != "" {
		state = strings.ToUpper(state[:1]) + state[1:]
	}
	kind := fmt.Sprintf("#%d", iss.Ref.Number)
	if iss.Ref.IsPR {
		kind = fmt.Sprintf("pull request #%d", iss.Ref.Number)
		if iss.Merged {
			state = "Merged"
		}
	}
	commentCount := plural(len(iss.Comments), "comment")
	if iss.CommentsTruncated {
		commentCount = fmt.Sprintf("%d+ comments (partial)", len(iss.Comments))
	}
	meta := fmt.Sprintf("%s · %s · opened by @%s on %s · %s",
		kind, state, actorName(iss.Author), when(iss.CreatedAt), commentCount)
	if !iss.ClosedAt.IsZero() {
		meta += " · " + strings.ToLower(state) + " on " + when(iss.ClosedAt)
	}
	lines := []string{"  " + styleTitle.Render(iss.Title), "  " + styleMeta.Render(meta)}
	if len(iss.Labels) > 0 {
		lines = append(lines, "  "+styleLabel.Render("["+strings.Join(iss.Labels, "] [")+"]"))
	}
	if notice := partialHistoryNotice(iss); notice != "" {
		lines = append(lines, "  "+styleWarn.Render("⚠ "+notice))
	}
	return lines
}

// conversation writes comments and timeline events in time order.
func conversation(iss *gh.Issue, width int, dark bool, b *strings.Builder) {
	var entries []entry
	for i := range iss.Comments {
		entries = append(entries, entry{iss.Comments[i].CreatedAt, &iss.Comments[i], nil})
	}
	for i := range iss.Timeline {
		entries = append(entries, entry{iss.Timeline[i].At, nil, &iss.Timeline[i]})
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].at.Before(entries[j].at) })

	for _, e := range entries {
		if e.comment == nil {
			fmt.Fprintf(b, "%s\n\n", eventLine(*e.event))
			continue
		}
		c := e.comment
		fmt.Fprintf(b, "%s\n", rule(width, fmt.Sprintf("@%s · %s", actorName(c.Author), when(c.CreatedAt))))
		if strings.TrimSpace(c.Body) == "" {
			b.WriteString(styleMeta.Render("(no comment)"))
		} else {
			b.WriteString(strings.TrimRight(markdown(c.Body, width, dark), "\n"))
		}
		b.WriteString("\n\n")
	}
	if notice := partialHistoryNotice(iss); notice != "" {
		fmt.Fprintf(b, "  %s\n\n", styleWarn.Render("⚠ "+notice))
	}
}

type entry struct {
	at      time.Time
	comment *gh.Comment
	event   *gh.Event
}

// eventLine is one timeline entry, e.g. "· @bob labeled this "bug" · 2026-11-01 09:00".
func eventLine(e gh.Event) string {
	var what string
	switch e.Kind {
	case "cross-referenced":
		what = "cross-referenced this"
		if s := e.Source; s != nil {
			ref := fmt.Sprintf("%s#%d", s.Repo, s.Number)
			what += " from " + link(s.URL, ref) + " " + strconv.Quote(s.Title)
		}
	case "referenced":
		what = "referenced this in commit " + e.Commit
	case "labeled":
		what = "labeled this " + strconv.Quote(e.Label)
	case "unlabeled":
		what = "removed the label " + strconv.Quote(e.Label)
	case "closed", "reopened", "merged":
		what = e.Kind + " this"
	case "connected":
		what = "linked this to another issue or pull request"
	default:
		what = e.Kind
	}
	return "  " + styleEvent.Render(fmt.Sprintf("· @%s %s · %s", actorName(e.Actor), what, when(e.At)))
}

// triageContent is the Mode 2 document before layout: a header line and the
// triage as Markdown, or an explanation of why there is none.
func (m *Model) triageContent() string {
	if m.cur == nil {
		switch {
		case m.loading:
			return styleMeta.Render("Fetching " + m.reqShort + "…")
		case m.fetchErr != nil:
			return m.fetchErrorContent()
		default:
			return styleMeta.Render("Load an issue first: press 1 and enter a URL.")
		}
	}
	var b strings.Builder
	b.WriteString(styleTitle.Render("AI triage"))
	head := " · " + m.cur.Ref.Short()
	if m.cfg.LLM.Model != "" {
		head += " · " + m.cfg.LLM.Model
	}
	fmt.Fprintf(&b, "%s\n", styleMeta.Render(head))
	if notice := partialHistoryNotice(m.cur); notice != "" {
		fmt.Fprintf(&b, "%s\n", styleWarn.Render("⚠ "+notice))
	}
	if m.prompt.Omitted > 0 {
		shown := len(m.cur.Comments) - m.prompt.Omitted
		if m.cur.CommentsTruncated {
			fmt.Fprintf(&b, "%s\n", styleMeta.Render(fmt.Sprintf("Prompt trimmed: based on %d of %d fetched comments (middle comments omitted to fit prompt).",
				shown, len(m.cur.Comments))))
		} else {
			fmt.Fprintf(&b, "%s\n", styleMeta.Render(fmt.Sprintf("Prompt trimmed: based on %d of %d comments (middle comments omitted to fit prompt).",
				shown, len(m.cur.Comments))))
		}
	}
	if n := m.prompt.TimelineOmitted; n > 0 {
		total := fmt.Sprintf("%d timeline events", len(m.cur.Timeline))
		if m.cur.TimelineTruncated {
			total = fmt.Sprintf("%d fetched timeline events", len(m.cur.Timeline))
		}
		fmt.Fprintf(&b, "%s\n", styleMeta.Render(fmt.Sprintf("Prompt trimmed: based on %d of %s (middle events omitted).",
			len(m.cur.Timeline)-n, total)))
	}
	b.WriteString("\n")
	b.WriteString(markdown(m.triageMarkdown(), m.width, m.dark))
	return b.String()
}

func (m *Model) triageMarkdown() string {
	switch m.triageState {
	case triageBlocked:
		return m.blockedHint()
	case triageFailed:
		return "**✗ Triage failed.** " + m.triageMsg + "\n\nPress `r` to try again.\n"
	case triageRunning:
		if strings.TrimSpace(m.triageText) == "" {
			return "_Analyzing with " + m.cfg.LLM.Model + "…_\n"
		}
	}
	return gh.Sanitize(m.triageText)
}

// blockedHint explains what to configure or fix. Mode 2 shows it until the
// user fixes the configuration/credential and presses r.
func (m *Model) blockedHint() string {
	path := filepath.Join(config.Dir(), "config.toml")
	var b strings.Builder
	switch {
	case m.cfgErr != nil:
		fmt.Fprintf(&b, "**⚠ The config file could not be read.**\n\n%s\n\n", m.cfgErr)
		b.WriteString("Press `r` after changing it.\n")
	case m.triageAuthErr:
		b.WriteString("**⚠ AI triage authentication failed.**\n\n")
		b.WriteString(m.triageMsg + "\n\n")
		if env := config.KeyEnv(m.cfg.LLM.ProviderName()); env != "" {
			fmt.Fprintf(&b, "Check `%s` (or `LLM_API_KEY` / `api_key` in `%s`), then press `r` to retry.\n", env, path)
		} else {
			fmt.Fprintf(&b, "Check your API key in `%s`, then press `r` to retry.\n", path)
		}
	default:
		b.WriteString("**⚠ AI triage is not configured.**\n\n")
		b.WriteString(m.triageMsg + ".\n\n")
		fmt.Fprintf(&b, "Create `%s` with, for example:\n\n```toml\n%s```\n", path, config.Example)
		b.WriteString("\nOr set `ANTHROPIC_API_KEY` and use `provider = \"anthropic\"`.\n\n")
		b.WriteString("Press `r` after changing it.\n")
	}
	return b.String()
}
