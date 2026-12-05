package app

import (
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// Link is a clickable run of cells on one row of a Document.
type Link struct {
	Row, Col, Width int // visible cells [Col, Col+Width) on Row
	Start, End      int // byte range of the visible text in Rows[Row]
	URL             string
	Group           int // segments of the same logical link share a Group
}

// Document is content laid out as screen rows, with its hyperlinks located.
type Document struct {
	Rows  []string
	Links []Link // in reading order
}

// osc8 matches one OSC 8 sequence: params (unused) and the URI, empty when
// the sequence closes a link.
var (
	osc8   = regexp.MustCompile("\x1b\\]8;([^;\x07\x1b]*);([^\x07\x1b]*)(?:\x07|\x1b\\\\)")
	sgrAny = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
)

type linkMeta struct {
	atStart bool // only whitespace preceded this segment on its row
	atEnd   bool // only whitespace followed this segment on its row
}

// Layout splits content into rows of at most width cells, drops every
// hyperlink allow rejects, and records where each remaining link is on
// screen. A link or SGR style split by wrapping is closed at the end of a row
// and reopened on the next, so each row is self-contained.
func Layout(content string, width int, allow func(string) bool) Document {
	var d Document
	var metas []linkMeta
	for _, line := range strings.Split(content, "\n") {
		carried := ""    // link left open by the previous row of this line
		carriedSGR := "" // SGR left open by the previous row of this line
		for _, row := range wrap(strings.ReplaceAll(line, "\t", "    "), width) {
			var out string
			var links []Link
			var rowMetas []linkMeta
			out, links, rowMetas, carried, carriedSGR = scan(row, carried, carriedSGR, allow, len(d.Rows))
			d.Rows = append(d.Rows, out)
			d.Links = append(d.Links, links...)
			metas = append(metas, rowMetas...)
		}
	}
	assignLinkGroups(d.Links, metas)
	return d
}

// assignLinkGroups links segments that belong to the same logical hyperlink:
// immediately adjacent segments on one row (for example, formatted link text
// split by Glamour), or wrapped continuations where only whitespace separates
// the end of one row's link from the start of the next row's link.
func assignLinkGroups(links []Link, metas []linkMeta) {
	group := 0
	for i := range links {
		if i > 0 {
			prev, cur := links[i-1], links[i]
			sameAdj := cur.Row == prev.Row && cur.Col == prev.Col+prev.Width
			sameWrap := cur.Row == prev.Row+1 && metas[i-1].atEnd && metas[i].atStart
			if cur.URL != prev.URL || (!sameAdj && !sameWrap) {
				group++
			}
		}
		links[i].Group = group
	}
}

// wrap breaks a line that is wider than width cells, at word boundaries where
// possible and anywhere when a word does not fit.
func wrap(line string, width int) []string {
	width = max(width, 1)
	if ansi.StringWidth(line) <= width {
		return []string{line}
	}
	var rows []string
	for _, piece := range strings.Split(ansi.Wrap(line, width, ""), "\n") {
		if ansi.StringWidth(piece) > width {
			piece = ansi.Hardwrap(piece, width, false)
		}
		rows = append(rows, strings.Split(piece, "\n")...)
	}
	return rows
}

// scan rewrites one row: it strips hyperlink parameters, applies allow, keeps
// SGR styles self-contained across wrapped rows, and returns the row, the
// links on it, their row-boundary metadata, and any link/SGR left open.
func scan(row, carried, carriedSGR string, allow func(string) bool, rowIdx int) (string, []Link, []linkMeta, string, string) {
	var out strings.Builder
	var links []Link
	var metas []linkMeta
	col := 0                // visible column of the next text
	cur := ""               // URL of the open link, "" when none
	start, colStart := 0, 0 // where the open link's visible text begins
	seenText := false       // whether non-whitespace text has appeared on this row
	linkAtStart := false
	sgr := carriedSGR

	closeLink := func() {
		if cur == "" {
			return
		}
		if col > colStart {
			links = append(links, Link{Row: rowIdx, Col: colStart, Width: col - colStart, Start: start, End: out.Len(), URL: cur})
			metas = append(metas, linkMeta{atStart: linkAtStart})
		}
		out.WriteString(ansi.ResetHyperlink())
		cur = ""
	}
	if sgr != "" {
		out.WriteString(sgr)
	}
	if carried != "" {
		out.WriteString(ansi.SetHyperlink(carried))
		cur, start, colStart, linkAtStart = carried, out.Len(), 0, true
	}
	for {
		i := strings.Index(row, "\x1b]8;")
		text := row
		if i >= 0 {
			text = row[:i]
		}
		out.WriteString(text)
		col += ansi.StringWidth(text)
		sgr = trackSGR(sgr, text)
		if !seenText && strings.TrimSpace(ansi.Strip(text)) != "" {
			seenText = true
		}
		if i < 0 {
			break
		}
		loc := osc8.FindStringIndex(row[i:])
		if loc == nil || loc[0] != 0 { // not a well-formed sequence: drop ESC and keep scanning
			out.WriteString("]8;")
			col += 3
			seenText = true
			row = row[i+4:]
			continue
		}
		seq := row[i : i+loc[1]]
		row = row[i+loc[1]:]
		_, uri, _ := strings.Cut(strings.TrimSuffix(strings.TrimSuffix(seq[4:], "\x1b\\"), "\x07"), ";")
		if uri == "" {
			closeLink()
			continue
		}
		closeLink()
		if allow(uri) {
			out.WriteString(ansi.SetHyperlink(uri))
			cur, start, colStart, linkAtStart = uri, out.Len(), col, !seenText
		}
	}
	leftOpen := cur
	closeLink()
	leftSGR := sgr
	if leftSGR != "" {
		out.WriteString("\x1b[0m")
	}
	outStr := out.String()
	for i := range links {
		if strings.TrimSpace(ansi.Strip(outStr[links[i].End:])) == "" {
			metas[i].atEnd = true
		}
	}
	return outStr, links, metas, leftOpen, leftSGR
}

func trackSGR(active, text string) string {
	if !strings.Contains(text, "\x1b[") {
		return active
	}
	for _, m := range sgrAny.FindAllString(text, -1) {
		switch {
		case m == "\x1b[m" || m == "\x1b[0m":
			active = ""
		case strings.HasPrefix(m, "\x1b[0;"):
			active = m
		default:
			active += m
		}
	}
	return active
}

// Highlight returns row with the link's cells shown in reverse video,
// re-enabling reverse video after any internal SGR reset inside the link.
func Highlight(row string, l Link) string {
	seg := row[l.Start:l.End]
	if strings.Contains(seg, "\x1b[") {
		seg = reenableReverse(seg)
	}
	return row[:l.Start] + "\x1b[7m" + seg + "\x1b[27m" + row[l.End:]
}

func reenableReverse(seg string) string {
	locs := sgrAny.FindAllStringIndex(seg, -1)
	if len(locs) == 0 {
		return seg
	}
	var b strings.Builder
	prev := 0
	for _, loc := range locs {
		seq := seg[loc[0]:loc[1]]
		b.WriteString(seg[prev:loc[1]])
		if sgrResetsReverse(seq) && ansi.StringWidth(seg[loc[1]:]) > 0 {
			b.WriteString("\x1b[7m")
		}
		prev = loc[1]
	}
	b.WriteString(seg[prev:])
	return b.String()
}

func sgrResetsReverse(seq string) bool {
	params := seq[2 : len(seq)-1]
	if params == "" {
		return true
	}
	for _, p := range strings.Split(params, ";") {
		if p == "" || p == "0" || p == "27" {
			return true
		}
	}
	return false
}
