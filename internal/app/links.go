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
}

// Document is content laid out as screen rows, with its hyperlinks located.
type Document struct {
	Rows  []string
	Links []Link // in reading order
}

// osc8 matches one OSC 8 sequence: params (unused) and the URI, empty when
// the sequence closes a link.
var osc8 = regexp.MustCompile("\x1b\\]8;([^;\x07\x1b]*);([^\x07\x1b]*)(?:\x07|\x1b\\\\)")

// Layout splits content into rows of at most width cells, drops every
// hyperlink allow rejects, and records where each remaining link is on
// screen. A link split by wrapping is closed at the end of a row and reopened
// on the next, so each row is self-contained.
func Layout(content string, width int, allow func(string) bool) Document {
	var d Document
	for _, line := range strings.Split(content, "\n") {
		carried := "" // link left open by the previous row of this line
		for _, row := range wrap(strings.ReplaceAll(line, "\t", "    "), width) {
			var out string
			var links []Link
			out, links, carried = scan(row, carried, allow, len(d.Rows))
			d.Rows = append(d.Rows, out)
			d.Links = append(d.Links, links...)
		}
	}
	return d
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

// scan rewrites one row: it strips the hyperlink parameters, applies allow,
// and returns the row, the links on it, and the link left open at its end.
func scan(row, carried string, allow func(string) bool, rowIdx int) (string, []Link, string) {
	var out strings.Builder
	var links []Link
	col := 0                // visible column of the next text
	cur := ""               // URL of the open link, "" when none
	start, colStart := 0, 0 // where the open link's visible text begins
	closeLink := func() {
		if cur == "" {
			return
		}
		if col > colStart {
			links = append(links, Link{rowIdx, colStart, col - colStart, start, out.Len(), cur})
		}
		out.WriteString(ansi.ResetHyperlink())
		cur = ""
	}
	if carried != "" {
		out.WriteString(ansi.SetHyperlink(carried))
		cur, start, colStart = carried, 0, 0
	}
	for {
		i := strings.Index(row, "\x1b]8;")
		text := row
		if i >= 0 {
			text = row[:i]
		}
		out.WriteString(text)
		col += ansi.StringWidth(text)
		if i < 0 {
			break
		}
		loc := osc8.FindStringIndex(row[i:])
		if loc == nil || loc[0] != 0 { // not a well-formed sequence: drop ESC and keep scanning
			out.WriteString("]8;")
			col += 3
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
			cur, start, colStart = uri, out.Len(), col
		}
	}
	leftOpen := cur
	closeLink()
	return out.String(), links, leftOpen
}

// Highlight returns row with the link's cells shown in reverse video.
func Highlight(row string, l Link) string {
	return row[:l.Start] + "\x1b[7m" + row[l.Start:l.End] + "\x1b[27m" + row[l.End:]
}
