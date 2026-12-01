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
	styleTab   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	styleDim   = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	styleAsk   = lipgloss.NewStyle().Foreground(lipgloss.Color("212"))
)

// markdown renders src as styled terminal text at most width cells wide.
// Links are OSC 8 hyperlinks whose text is shown and URL hidden, as on
// github.com.
func markdown(src string, width int, dark bool) string {
	src = gh.Sanitize(src)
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
	return out
}

// httpOnly is the Mode 1 link rule: any http or https URL is clickable.
// Other schemes (mailto:, javascript:, file:, …) stay plain text.
func httpOnly(u string) bool {
	p, err := url.Parse(u)
	return err == nil && p.Hostname() != "" && p.User == nil &&
		(p.Scheme == "http" || p.Scheme == "https") &&
		strings.IndexFunc(u, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

var urlPattern = regexp.MustCompile("https?://[^\\s<>\"'`\\[\\]{}]+")

// knownURLs returns the Mode 2 link rule: a URL is clickable only if it
// occurs in the fetched issue. Everything the model writes is shaped by
// third-party text, so it cannot talk the user into opening a made-up link.
func knownURLs(iss *gh.Issue) func(string) bool {
	set := map[string]bool{}
	add := func(s string) {
		for _, u := range urlPattern.FindAllString(s, -1) {
			set[normalizeURL(trimPunctuation(u))] = true
		}
	}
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

// trimPunctuation removes sentence punctuation and unbalanced closing
// parentheses that a URL picked up from the Markdown around it.
func trimPunctuation(u string) string {
	for {
		v := strings.TrimRight(u, ".,;:!?")
		if strings.HasSuffix(v, ")") && strings.Count(v, ")") > strings.Count(v, "(") {
			v = v[:len(v)-1]
		}
		if v == u {
			return u
		}
		u = v
	}
}

func normalizeURL(u string) string {
	if p, err := url.Parse(u); err == nil {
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
	meta := fmt.Sprintf("%s · %s · opened by @%s on %s · %s",
		kind, state, iss.Author, when(iss.CreatedAt), plural(len(iss.Comments), "comment"))
	if !iss.ClosedAt.IsZero() {
		meta += " · " + strings.ToLower(state) + " on " + when(iss.ClosedAt)
	}
	lines := []string{"  " + styleTitle.Render(iss.Title), "  " + styleMeta.Render(meta)}
	if len(iss.Labels) > 0 {
		lines = append(lines, "  "+styleLabel.Render("["+strings.Join(iss.Labels, "] [")+"]"))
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
		fmt.Fprintf(b, "%s\n", rule(width, fmt.Sprintf("@%s · %s", c.Author, when(c.CreatedAt))))
		if strings.TrimSpace(c.Body) == "" {
			b.WriteString(styleMeta.Render("(no comment)"))
		} else {
			b.WriteString(strings.TrimRight(markdown(c.Body, width, dark), "\n"))
		}
		b.WriteString("\n\n")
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
	return "  " + styleEvent.Render(fmt.Sprintf("· @%s %s · %s", e.Actor, what, when(e.At)))
}

// triageContent is the Mode 2 document before layout: a header line and the
// triage as Markdown, or an explanation of why there is none.
func (m *Model) triageContent() string {
	if m.cur == nil {
		return styleMeta.Render("Load an issue first: press 1 and enter a URL.")
	}
	var b strings.Builder
	b.WriteString(styleTitle.Render("AI triage"))
	head := " · " + m.cur.Ref.Short()
	if m.cfg.LLM.Model != "" {
		head += " · " + m.cfg.LLM.Model
	}
	fmt.Fprintf(&b, "%s\n", styleMeta.Render(head))
	if m.prompt.Omitted > 0 {
		fmt.Fprintf(&b, "%s\n", styleMeta.Render(fmt.Sprintf("Based on %d of %d comments.",
			len(m.cur.Comments)-m.prompt.Omitted, len(m.cur.Comments))))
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

// blockedHint explains what to configure. Mode 2 shows it until the user
// fixes the configuration and presses r.
func (m *Model) blockedHint() string {
	path := filepath.Join(config.Dir(), "config.toml")
	var b strings.Builder
	if m.cfgErr != nil {
		fmt.Fprintf(&b, "**⚠ The config file could not be read.**\n\n%s\n\n", m.cfgErr)
	} else {
		b.WriteString("**⚠ AI triage is not configured.**\n\n")
		b.WriteString(m.triageMsg + ".\n\n")
		fmt.Fprintf(&b, "Create `%s` with, for example:\n\n```toml\n%s```\n", path, config.Example)
		b.WriteString("\nOr set `ANTHROPIC_API_KEY` and use `provider = \"anthropic\"`.\n")
	}
	b.WriteString("\nPress `r` after changing it.\n")
	return b.String()
}
