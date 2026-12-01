package app

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/tommyming/terminal-gh-issue/internal/gh"
)

const (
	open = "\x1b]8;id=1;"
	bell = "\x07"
	shut = "\x1b]8;;\x07"
	st   = "\x1b[4m" // underline on, as a style inside a link
	unst = "\x1b[24m"
)

// opens counts hyperlink starts in a row; closes counts hyperlink ends.
func opens(row string) int  { return strings.Count(row, "\x1b]8;") - strings.Count(row, shut) }
func closes(row string) int { return strings.Count(row, shut) }

func TestLayout(t *testing.T) {
	t.Run("links are located and disallowed ones are dropped", func(t *testing.T) {
		content := "See " + open + "https://a.example/x" + bell + st + "docs" + unst + shut +
			" and " + open + "javascript:alert(1)" + bell + "evil" + shut + " end\n" +
			open + "https://b.example/" + bell + "wide 中文" + shut
		d := Layout(content, 80, httpOnly)
		if len(d.Rows) != 2 {
			t.Fatalf("%d rows: %q", len(d.Rows), d.Rows)
		}
		want := []Link{
			{0, 4, 4, 0, 0, "https://a.example/x"},
			{1, 0, 9, 0, 0, "https://b.example/"},
		}
		if len(d.Links) != 2 {
			t.Fatalf("%d links: %+v", len(d.Links), d.Links)
		}
		for i, w := range want {
			l := d.Links[i]
			if l.Row != w.Row || l.Col != w.Col || l.Width != w.Width || l.URL != w.URL {
				t.Errorf("link %d = %+v, want %+v", i, l, w)
			}
			// The byte range must cover exactly the visible link text.
			if got := ansi.Strip(d.Rows[l.Row][l.Start:l.End]); got != map[int]string{0: "docs", 1: "wide 中文"}[i] {
				t.Errorf("link %d covers %q", i, got)
			}
		}
		if strings.Contains(d.Rows[0], "javascript:") || !strings.Contains(d.Rows[0], "evil") {
			t.Errorf("non-web link: %q", d.Rows[0])
		}
		if opens(d.Rows[0]) != 1 || closes(d.Rows[0]) != 1 {
			t.Errorf("row is not self-contained: %q", d.Rows[0])
		}
	})

	t.Run("a wrapped link is one link on several rows", func(t *testing.T) {
		content := open + "https://a.example/" + bell + strings.Repeat("word ", 6) + shut
		d := Layout(content, 12, httpOnly)
		if len(d.Rows) < 2 {
			t.Fatalf("%d rows: %q", len(d.Rows), d.Rows)
		}
		for i, row := range d.Rows {
			if ansi.StringWidth(row) > 12 || opens(row) != 1 || closes(row) != 1 {
				t.Errorf("row %d: %q", i, row)
			}
		}
		for i, l := range d.Links {
			if l.Row != i || l.URL != "https://a.example/" {
				t.Errorf("link %d = %+v", i, l)
			}
		}
		if a, b := linkGroup(d.Links, 0); a != 0 || b != len(d.Links)-1 {
			t.Errorf("group = [%d, %d] of %d", a, b, len(d.Links))
		}
		if text := strings.Join(strings.Fields(ansi.Strip(strings.Join(d.Rows, " "))), " "); text != "word word word word word word" {
			t.Errorf("text = %q", text)
		}
	})

	t.Run("long unbreakable text is hard-wrapped, tabs expanded", func(t *testing.T) {
		d := Layout(strings.Repeat("x", 30)+"\ta\tb", 10, httpOnly)
		var got []string
		for _, row := range d.Rows {
			if ansi.StringWidth(row) > 10 {
				t.Errorf("row too wide: %q", row)
			}
			got = append(got, ansi.Strip(row))
		}
		if len(d.Rows) != 4 || got[3] != "a    b" {
			t.Errorf("rows = %q", got)
		}
	})

	t.Run("highlight covers the link text only", func(t *testing.T) {
		d := Layout("ab "+open+"https://a.example/"+bell+"link"+shut+" cd", 40, httpOnly)
		got := Highlight(d.Rows[0], d.Links[0])
		if want := "ab \x1b]8;;https://a.example/\x07" + "\x1b[7m" + "link" + "\x1b[27m" + shut + " cd"; got != want {
			t.Errorf("got %q\nwant %q", got, want)
		}
	})
}

func TestKnownURLs(t *testing.T) {
	iss := &gh.Issue{
		Body: "See [docs](https://a.example/x_(y)) and https://b.example/p.) now [mail](mailto:x@y.z) plus https://c.example/a?x=1#frag, ok.",
		URL:  "https://github.com/o/r/issues/1",
		Comments: []gh.Comment{
			{Body: "<https://d.example/z>", URL: "https://github.com/o/r/issues/1#issuecomment-5"},
		},
		Timeline: []gh.Event{{Kind: "cross-referenced", Source: &gh.CrossRef{Repo: "o/other", Number: 2, URL: "https://github.com/o/other/issues/2"}}},
	}
	allow := knownURLs(iss)
	for u, want := range map[string]bool{
		"https://a.example/x_(y)":                        true,
		"https://b.example/p":                            true,
		"https://c.example/a?x=1#frag":                   true,
		"https://d.example/z":                            true,
		"https://github.com/o/r/issues/1":                true,
		"https://github.com/o/r/issues/1#issuecomment-5": true,
		"https://github.com/o/other/issues/2":            true,
		"https://a.example/":                             false, // a prefix is not an occurrence
		"https://evil.example/pwn":                       false,
		"mailto:x@y.z":                                   false,
	} {
		if got := allow(u); got != want {
			t.Errorf("allow(%s) = %v", u, got)
		}
	}
	if httpOnly("mailto:x@y.z") || httpOnly("javascript:alert(1)") || httpOnly("file:///etc/passwd") || !httpOnly("https://x.example") {
		t.Error("httpOnly accepts a non-web scheme")
	}
}
