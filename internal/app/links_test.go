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
			{Row: 0, Col: 4, Width: 4, URL: "https://a.example/x"},
			{Row: 1, Col: 0, Width: 9, URL: "https://b.example/"},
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
			// Continuation rows must start after the OSC 8 opening sequence.
			if seg := d.Rows[l.Row][l.Start:l.End]; strings.Contains(seg, "\x1b]8;") {
				t.Errorf("link %d slice includes OSC 8 sequence: %q", i, seg)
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

	t.Run("malformed OSC 8 does not bypass filtering for later links", func(t *testing.T) {
		row := "\x1b]8;;unterminated " + open + "file:///etc/passwd" + bell + "secret" + shut +
			" and " + open + "https://ok.example/" + bell + "ok" + shut
		d := Layout(row, 80, httpOnly)
		if len(d.Links) != 1 || d.Links[0].URL != "https://ok.example/" {
			t.Fatalf("links = %+v, want only https://ok.example/", d.Links)
		}
		if strings.Contains(d.Rows[0], "file:///etc/passwd") {
			t.Errorf("disallowed link leaked into row: %q", d.Rows[0])
		}
	})

	t.Run("wrapped SGR styles reset on each row and carry onto continuation rows", func(t *testing.T) {
		d := Layout("\x1b[2mhello world foo bar baz\x1b[0m", 12, httpOnly)
		if len(d.Rows) < 2 {
			t.Fatalf("expected wrapped rows, got %q", d.Rows)
		}
		if !strings.HasSuffix(d.Rows[0], "\x1b[0m") {
			t.Errorf("row 0 leaves SGR open: %q", d.Rows[0])
		}
		if !strings.HasPrefix(d.Rows[1], "\x1b[2m") {
			t.Errorf("row 1 lost carried SGR: %q", d.Rows[1])
		}
	})

	t.Run("highlight survives internal SGR resets", func(t *testing.T) {
		row := "\x1b]8;;https://a.example/\x07\x1b[1mbold\x1b[0m plain\x1b]8;;\x07"
		d := Layout(row, 40, httpOnly)
		got := Highlight(d.Rows[0], d.Links[0])
		if !strings.Contains(got, "\x1b[0m\x1b[7m plain\x1b[27m") {
			t.Errorf("highlight did not re-enable reverse after reset: %q", got)
		}
	})

	t.Run("formatted markdown link is one group while separate identical URLs stay distinct", func(t *testing.T) {
		md := "See [**bold** and `code` and plain](https://a.example/) here.\n\n- [first](https://b.example/)\n- [second](https://b.example/)"
		d := Layout(markdown(md, 30, true), 30, httpOnly)
		var aGroups, bGroups []int
		for _, l := range d.Links {
			switch l.URL {
			case "https://a.example/":
				aGroups = append(aGroups, l.Group)
			case "https://b.example/":
				bGroups = append(bGroups, l.Group)
			}
		}
		if len(aGroups) < 2 {
			t.Fatalf("expected multiple segments for formatted link, got %v", aGroups)
		}
		for _, g := range aGroups[1:] {
			if g != aGroups[0] {
				t.Errorf("formatted link split across groups: %v", aGroups)
			}
		}
		if len(bGroups) != 2 || bGroups[0] == bGroups[1] {
			t.Errorf("separate bullet links with same URL were merged: %v", bGroups)
		}
	})
}

func TestMarkdownControlEntitiesCannotBypassSanitization(t *testing.T) {
	t.Run("inline code entity cannot bypass OSC 8 allowlist in either mode", func(t *testing.T) {
		md := "`&#x1b;]8;;` [click](file:///etc/passwd) and [evil](https://evil.example/pwn) and [ok](https://ok.example/)"
		rendered := markdown(md, 80, true)

		d1 := Layout(rendered, 80, httpOnly)
		for _, l := range d1.Links {
			if l.URL == "file:///etc/passwd" {
				t.Fatalf("Mode 1 accepted file:// link: %+v", d1.Links)
			}
		}
		if strings.Contains(strings.Join(d1.Rows, "\n"), "file:///etc/passwd") {
			t.Fatalf("Mode 1 row leaked file:// OSC 8: %q", d1.Rows)
		}

		allowKnown := knownURLs(&gh.Issue{Body: "https://ok.example/"})
		d2 := Layout(rendered, 80, allowKnown)
		if len(d2.Links) != 1 || d2.Links[0].URL != "https://ok.example/" {
			t.Fatalf("Mode 2 links = %+v, want only https://ok.example/", d2.Links)
		}
		joined := strings.Join(d2.Rows, "\n")
		if strings.Contains(joined, "evil.example") || strings.Contains(joined, "file:///etc/passwd") {
			t.Fatalf("Mode 2 rows leaked disallowed OSC 8: %q", d2.Rows)
		}
	})

	t.Run("numeric control entities cannot inject escapes or controls", func(t *testing.T) {
		inputs := []string{
			"a &#x1b;]52;c;Zm9v&#x07; b",
			"a &#27;]7501;state=done&#7; b",
			"a &#x1b]52;c;Zm9v&#x07 b",
			"a &#00027;[31mred b",
			"<div>&#x1b;[31mred</div>",
			"a &#x7f; &#157;52;c;Zm9v&#156; &#0; b",
		}
		for _, md := range inputs {
			out := markdown(md, 80, true)
			for _, bad := range []string{"\x1b]52;", "\x1b]7501;", "\x1b[31m", "\x07", "\x7f", "\x00", "\u009d"} {
				if strings.Contains(out, bad) {
					t.Errorf("markdown(%q) leaked %q in %q", md, bad, out)
				}
			}
		}
	})

	t.Run("legitimate HTML entities survive", func(t *testing.T) {
		out := ansi.Strip(markdown("a &lt;b&gt; &amp; &#x2603;", 80, true))
		if !strings.Contains(out, "<b> & ☃") {
			t.Errorf("legitimate entities mangled: %q", out)
		}
	})

	t.Run("sanitizeRendered strips non-SGR and non-OSC8 sequences", func(t *testing.T) {
		in := "\x1b[31mred\x1b[0m\x1b]52;c;Zm9v\x07\x1b[2J\x1b]8;;https://a.example/\x07ok\x1b]8;;\x07\x1b[38;2;1\x7f\u009b"
		got := sanitizeRendered(in)
		want := "\x1b[31mred\x1b[0m\x1b]8;;https://a.example/\x07ok\x1b]8;;\x07"
		if got != want {
			t.Errorf("sanitizeRendered = %q, want %q", got, want)
		}
	})
}

func TestKnownURLs(t *testing.T) {
	iss := &gh.Issue{
		Title: "Crash on https://title.example/issue",
		Body: "See [docs](https://a.example/x_(y)) and https://b.example/p.) now [mail](mailto:x@y.z) plus " +
			"https://c.example/a?x=1#frag, https://e.example/api?filter[status]=open, " +
			"**https://f.example/bold**, *https://em.example/italic*, ~~https://st.example/strike~~, " +
			"HTTPS://G.EXAMPLE/Path, and https://h.example/q?a=1&amp;b=2 ok.\n" +
			"Literal endings: [ref](https://tilde.example/y~) and [star](https://star.example/y*) and " +
			"<https://angle.example/w~> and bare https://bare.example/z~ and *note* https://lit.example/end*.\n" +
			"URL label: [https://label.example/x](https://dest.example/y) and " +
			"[https://qlabel.example/api?filter[status]=open](https://qdest.example/ok).",
		URL: "https://github.com/o/r/issues/1",
		Comments: []gh.Comment{
			{Body: "<https://d.example/z>", URL: "https://github.com/o/r/issues/1#issuecomment-5"},
		},
		Timeline: []gh.Event{{Kind: "cross-referenced", Source: &gh.CrossRef{Repo: "o/other", Number: 2, URL: "https://github.com/o/other/issues/2"}}},
	}
	allow := knownURLs(iss)
	for u, want := range map[string]bool{
		"https://title.example/issue":                     true,
		"https://a.example/x_(y)":                         true,
		"https://b.example/p":                             true,
		"https://c.example/a?x=1#frag":                    true,
		"https://d.example/z":                             true,
		"https://e.example/api?filter[status]=open":       true,
		"https://f.example/bold":                          true,
		"https://em.example/italic":                       true,
		"https://st.example/strike":                       true,
		"https://g.example/Path":                          true,
		"https://h.example/q?a=1&b=2":                     true,
		"https://tilde.example/y~":                        true,
		"https://tilde.example/y":                         false,
		"https://star.example/y*":                         true,
		"https://star.example/y":                          false,
		"https://angle.example/w~":                        true,
		"https://angle.example/w":                         false,
		"https://bare.example/z~":                         true,
		"https://bare.example/z":                          false,
		"https://lit.example/end*":                        true,
		"https://lit.example/end":                         false,
		"https://label.example/x":                         true,
		"https://dest.example/y":                          true,
		"https://label.example/x](https://dest.example/y": false,
		"https://qlabel.example/api?filter[status]=open":  true,
		"https://qdest.example/ok":                        true,
		"https://github.com/o/r/issues/1":                 true,
		"https://github.com/o/r/issues/1#issuecomment-5":  true,
		"https://github.com/o/other/issues/2":             true,
		"https://a.example/":                              false, // a prefix is not an occurrence
		"https://evil.example/pwn":                        false,
		"mailto:x@y.z":                                    false,
	} {
		if got := allow(u); got != want {
			t.Errorf("allow(%s) = %v, want %v", u, got, want)
		}
	}
	if httpOnly("mailto:x@y.z") || httpOnly("javascript:alert(1)") || httpOnly("file:///etc/passwd") || !httpOnly("https://x.example") {
		t.Error("httpOnly accepts a non-web scheme")
	}
}
