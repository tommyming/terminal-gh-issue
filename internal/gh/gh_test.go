package gh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseURL(t *testing.T) {
	tests := []struct {
		in   string
		want Ref
		err  error
	}{
		{"https://github.com/owner/repo/issues/123", Ref{"owner", "repo", 123, false}, nil},
		{"http://github.com/o/r/pull/45", Ref{"o", "r", 45, true}, nil},
		{"github.com/o/r/issues/1", Ref{"o", "r", 1, false}, nil},
		{"www.github.com/o/r/issues/1", Ref{"o", "r", 1, false}, nil},
		{"https://GitHub.com/O/R/ISSUES/9/", Ref{"O", "R", 9, false}, nil},
		{"https://github.com/o/r/issues/9#issuecomment-123", Ref{"o", "r", 9, false}, nil},
		{"https://github.com/o/r/issues/9?tparam=1", Ref{"o", "r", 9, false}, nil},
		{"  https://github.com/o-name/r.with.dot_x/issues/3  ", Ref{"o-name", "r.with.dot_x", 3, false}, nil},
		{"https://github.com/o/r/pull/45/files", Ref{"o", "r", 45, true}, nil},
		{"https://github.com/o/r/pull/45/commits", Ref{"o", "r", 45, true}, nil},
		{"https://github.com/o/r/pull/45/commits/0123456789abcdef", Ref{"o", "r", 45, true}, nil},
		{"https://github.com/o/r/pull/45/checks", Ref{"o", "r", 45, true}, nil},

		{"https://gitlab.com/o/r/issues/1", Ref{}, ErrNotGitHub},
		{"https://gitlab.com/group/sub/repo/-/issues/1", Ref{}, ErrNotGitHub},
		{"https://gitlab.com/group/repo/-/merge_requests/12", Ref{}, ErrNotGitHub},
		{"https://ghe.corp.example/o/r/issues/1", Ref{}, ErrNotGitHub},
		{"https://ghe.corp.example:8443/o/r/issues/1", Ref{}, ErrNotGitHub},
		{"https://github.com/o/r", Ref{}, ErrMalformed},
		{"https://github.com/o/r/pulls/1", Ref{}, ErrMalformed},
		{"https://www.github.com/o/r/pulls/1", Ref{}, ErrMalformed},
		{"https://www.github.com/o/r/issues/0", Ref{}, ErrMalformed},
		{"https://github.com/o/r/issues/45/files", Ref{}, ErrMalformed},
		{"https://github.com/o/r/issues/0", Ref{}, ErrMalformed},
		{"https://github.com/o/r/issues/999999999999999999999999", Ref{}, ErrMalformed},
		{"https://github.com/o/../issues/1", Ref{}, ErrMalformed},
		{"https://github.com/o/r/issues/1/not-an-issue", Ref{}, ErrMalformed},
		{"https://github.com/o/r/issues/", Ref{}, ErrMalformed},
		{"hello", Ref{}, ErrMalformed},
		{"", Ref{}, ErrMalformed},
	}
	for _, tt := range tests {
		got, err := ParseURL(tt.in)
		if !errors.Is(err, tt.err) {
			t.Errorf("ParseURL(%q) error = %v, want %v", tt.in, err, tt.err)
			continue
		}
		if err == nil && got != tt.want {
			t.Errorf("ParseURL(%q) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
	ref := Ref{"o", "r", 7, true}
	if ref.URL() != "https://github.com/o/r/pull/7" || ref.Short() != "o/r#7" {
		t.Errorf("got %q and %q", ref.URL(), ref.Short())
	}
}

func TestSanitize(t *testing.T) {
	tests := []struct{ in, want string }{
		{"\x1b[2J\x1b]0;pwned\x07\x1b]7501;state=done\x07ok", "ok"},
		{"\x1b]52;c;Zm9v\x07copied?", "copied?"},
		{"line1\r\nline2\r\n", "line1\nline2\n"},
		{"tab\there\nnewline", "tab\there\nnewline"},
		{"\x00\x01\x1f\x7f", ""},
		{"nel\u0085sep\u009f", "nelsep"},
		{"\xff\xfe", "\uFFFD\uFFFD"},
		{"héllo 中文 😀 ok", "héllo 中文 😀 ok"},
		// Whole sequences go, whatever their form.
		{"\x1b]0;title\x1b\\after", "after"},
		{"\x1bP+q544e\x1b\\x", "x"},
		{"\x1b(Bz", "z"},
		{"\x1b7\x1b8w", "w"},
		{"\x1b[38;2;1;2;3m\x1b[0mcolor", "color"},
		{"\x1b]52;c;unterminated", ""},
		{"\x1b]52;c;cancel\x1b[0mrest", "rest"},
		{"hi\x1b[38;2;1;2;3", "hi"},
		{"\x1b[123\x1b[0mok", "ok"},
		// Lone control bytes and lone CR are dropped too.
		{"\x01\x02", ""},
		{"a\rb", "ab"},
	}
	for _, tt := range tests {
		if got := Sanitize(tt.in); got != tt.want {
			t.Errorf("Sanitize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// fakeServer serves one issue with two pages of comments and a timeline.
func fakeServer(t *testing.T, status int) (*Client, *[]http.Header) {
	t.Helper()
	mux := http.NewServeMux()
	var server *httptest.Server
	var headers []http.Header
	record := func(w http.ResponseWriter, r *http.Request) bool {
		headers = append(headers, r.Header.Clone())
		if status != 0 {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "1800000000")
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
			return false
		}
		return true
	}
	write := func(w http.ResponseWriter, v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Error(err)
		}
	}
	mux.HandleFunc("/repos/o/r/issues/1", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		write(w, map[string]any{
			"number": 1, "title": "Title \x1b[31mred", "state": "open",
			"body": "Body \x1b]52;c;evil\x07 text", "user": map[string]any{"login": "alice"},
			"created_at": "2026-11-02T10:00:00Z", "closed_at": nil,
			"labels":       []map[string]string{{"name": "bug"}, {"name": "help \x1b[0m wanted"}},
			"html_url":     "https://github.com/o/r/pull/1",
			"pull_request": map[string]any{"merged_at": "2026-11-03T00:00:00Z"},
		})
	})
	mux.HandleFunc("/repos/o/r/issues/1/comments", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		if r.URL.Query().Get("page") == "2" {
			write(w, []map[string]any{{"user": map[string]any{"login": "bob"}, "created_at": "2026-11-02T12:00:00Z", "body": "second \x1b[2J", "html_url": "javascript:alert(1)"}})
			return
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues/1/comments?per_page=100&page=2>; rel="next"`, server.URL))
		write(w, []map[string]any{{"user": map[string]any{"login": "alice"}, "created_at": "2026-11-02T11:00:00Z", "body": "first", "html_url": "https://github.com/o/r/pull/1#issuecomment-10"}})
	})
	mux.HandleFunc("/repos/o/r/issues/1/timeline", func(w http.ResponseWriter, r *http.Request) {
		if !record(w, r) {
			return
		}
		write(w, []map[string]any{
			{"event": "commented", "actor": map[string]any{"login": "x"}, "created_at": "2026-11-01T00:00:00Z"},
			{"event": "subscribed", "actor": map[string]any{"login": "x"}, "created_at": "2026-11-01T00:00:00Z"},
			{"event": "referenced", "actor": map[string]any{"login": "dave"}, "created_at": "2026-11-01T00:00:00Z", "commit_id": "0123456789abcdef"},
			{"event": "labeled", "actor": map[string]any{"login": "bob"}, "label": map[string]any{"name": "bug"}, "created_at": "2026-11-01T01:00:00Z"},
			{"event": "cross-referenced", "actor": map[string]any{"login": "carol"}, "created_at": "2026-11-01T02:00:00Z", "source": map[string]any{"issue": map[string]any{
				"number": 12, "title": "Other \x1b[0m", "html_url": "https://github.com/o/other/pull/12",
				"repository_url": "https://api.github.com/repos/o/other", "pull_request": map[string]any{"url": "u"}}}},
		})
	})
	server = httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return &Client{BaseURL: server.URL, Token: "tok", HTTP: server.Client()}, &headers
}

func TestFetch(t *testing.T) {
	c, headers := fakeServer(t, 0)
	var progress [][2]int
	iss, err := c.Fetch(context.Background(), Ref{"o", "r", 1, false}, func(done, total int) {
		progress = append(progress, [2]int{done, total})
	})
	if err != nil {
		t.Fatal(err)
	}
	if iss.Title != "Title red" || iss.Body != "Body  text" {
		t.Errorf("issue text not sanitized: %q %q", iss.Title, iss.Body)
	}
	if !iss.Ref.IsPR || !iss.Merged || iss.URL != "https://github.com/o/r/pull/1" || iss.Author != "alice" || iss.ClosedAt.IsZero() {
		t.Errorf("unexpected issue: %+v", iss)
	}
	if !reflect.DeepEqual(iss.Labels, []string{"bug", "help  wanted"}) {
		t.Errorf("labels = %q", iss.Labels)
	}
	if len(iss.Comments) != 2 || iss.Comments[1].Author != "bob" || iss.Comments[1].Body != "second " {
		t.Errorf("pagination failed: %+v", iss.Comments)
	}
	// A non-web permalink is dropped rather than made clickable.
	if iss.Comments[0].URL != "https://github.com/o/r/pull/1#issuecomment-10" || iss.Comments[1].URL != "" {
		t.Errorf("comment URLs = %q %q", iss.Comments[0].URL, iss.Comments[1].URL)
	}
	var kinds []string
	for _, e := range iss.Timeline {
		kinds = append(kinds, e.Kind)
	}
	if !reflect.DeepEqual(kinds, []string{"referenced", "labeled", "cross-referenced"}) {
		t.Errorf("timeline kinds = %v", kinds)
	}
	x := iss.Timeline[2].Source
	if iss.Timeline[0].Commit != "0123456" || x == nil || x.Repo != "o/other" || !x.IsPR || x.Title != "Other " || x.Number != 12 {
		t.Errorf("timeline content: %+v %+v", iss.Timeline[0], x)
	}
	if !reflect.DeepEqual(progress, [][2]int{{1, 3}, {2, 3}, {3, 3}}) {
		t.Errorf("progress = %v", progress)
	}
	if len(*headers) != 4 {
		t.Fatalf("%d requests, want 4", len(*headers))
	}
	for _, h := range *headers {
		if h.Get("Authorization") != "Bearer tok" || h.Get("Accept") != "application/vnd.github+json" ||
			h.Get("X-GitHub-Api-Version") != "2022-11-28" || h.Get("User-Agent") == "" {
			t.Errorf("missing headers: %v", h)
		}
	}

	t.Run("transferred issue updates Ref and fetches canonical subresources", func(t *testing.T) {
		mux := http.NewServeMux()
		var paths []string
		mux.HandleFunc("/repos/old/repo/issues/1", func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			http.Redirect(w, r, "/repos/new/repo/issues/42", http.StatusMovedPermanently)
		})
		mux.HandleFunc("/repos/new/repo/issues/42", func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			fmt.Fprint(w, `{"number":42,"title":"Moved","state":"open","user":{"login":"alice"},"created_at":"2026-11-02T10:00:00Z","body":"hi","html_url":"https://github.com/new/repo/issues/42"}`)
		})
		mux.HandleFunc("/repos/new/repo/issues/42/comments", func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			fmt.Fprint(w, `[]`)
		})
		mux.HandleFunc("/repos/new/repo/issues/42/timeline", func(w http.ResponseWriter, r *http.Request) {
			paths = append(paths, r.URL.Path)
			fmt.Fprint(w, `[]`)
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		client := &Client{BaseURL: srv.URL, HTTP: srv.Client()}
		iss, err := client.Fetch(context.Background(), Ref{Owner: "old", Repo: "repo", Number: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantRef := Ref{Owner: "new", Repo: "repo", Number: 42}
		if iss.Ref != wantRef || iss.URL != "https://github.com/new/repo/issues/42" {
			t.Fatalf("ref=%+v url=%q", iss.Ref, iss.URL)
		}
		wantPaths := []string{"/repos/old/repo/issues/1", "/repos/new/repo/issues/42", "/repos/new/repo/issues/42/comments", "/repos/new/repo/issues/42/timeline"}
		if !reflect.DeepEqual(paths, wantPaths) {
			t.Errorf("paths = %v, want %v", paths, wantPaths)
		}
	})

	t.Run("pagination stops at maxPages and marks truncation", func(t *testing.T) {
		old := maxPages
		maxPages = 2
		defer func() { maxPages = old }()
		var srv *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("/repos/o/r/issues/1", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"number":1,"title":"Big","state":"open","user":{"login":"a"},"created_at":"2026-11-02T10:00:00Z","html_url":"https://github.com/o/r/issues/1"}`)
		})
		mux.HandleFunc("/repos/o/r/issues/1/comments", func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.Query().Get("page")
			switch p {
			case "":
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues/1/comments?page=2>; rel="next"`, srv.URL))
			case "2":
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/o/r/issues/1/comments?page=3>; rel="next"`, srv.URL))
			case "3":
				t.Error("fetched page beyond maxPages")
			}
			fmt.Fprint(w, `[{"user":{"login":"a"},"created_at":"2026-11-02T11:00:00Z","body":"c"}]`)
		})
		mux.HandleFunc("/repos/o/r/issues/1/timeline", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		})
		srv = httptest.NewServer(mux)
		defer srv.Close()
		iss, err := (&Client{BaseURL: srv.URL, HTTP: srv.Client()}).Fetch(context.Background(), Ref{Owner: "o", Repo: "r", Number: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(iss.Comments) != 2 || !iss.CommentsTruncated || iss.TimelineTruncated {
			t.Errorf("comments=%d trunc=%v timelineTrunc=%v", len(iss.Comments), iss.CommentsTruncated, iss.TimelineTruncated)
		}
	})
}

func TestFetchErrors(t *testing.T) {
	t.Run("primary rate limit unauthenticated", func(t *testing.T) {
		c, _ := fakeServer(t, http.StatusForbidden)
		c.Token = ""
		_, err := c.Fetch(context.Background(), Ref{"o", "r", 1, false}, nil)
		var e *Error
		if !errors.As(err, &e) || e.RateLimit == nil || e.RateLimit.Authenticated || !e.RateLimit.Reset.Equal(time.Unix(1800000000, 0)) || e.RateLimit.RetryAfter != 30*time.Second {
			t.Fatalf("got %v", err)
		}
		if msg := e.Error(); !strings.Contains(msg, "rate limit") || !strings.Contains(msg, "GITHUB_TOKEN") || !strings.Contains(msg, time.Unix(1800000000, 0).Local().Format("15:04")) {
			t.Errorf("message = %q", msg)
		}
	})
	t.Run("primary rate limit authenticated omits GITHUB_TOKEN hint", func(t *testing.T) {
		c, _ := fakeServer(t, http.StatusForbidden)
		_, err := c.Fetch(context.Background(), Ref{"o", "r", 1, false}, nil)
		var e *Error
		if !errors.As(err, &e) || e.RateLimit == nil || !e.RateLimit.Authenticated {
			t.Fatalf("got %v", err)
		}
		if msg := e.Error(); strings.Contains(msg, "GITHUB_TOKEN") || !strings.Contains(msg, "Wait for the rate limit window to reset") {
			t.Errorf("message = %q", msg)
		}
	})
	t.Run("zero reset epoch falls back to Retry-After", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "0")
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()
		_, err := (&Client{BaseURL: srv.URL, HTTP: srv.Client()}).Fetch(context.Background(), Ref{"o", "r", 1, false}, nil)
		var e *Error
		if !errors.As(err, &e) || e.RateLimit == nil || !e.RateLimit.Reset.IsZero() || e.RateLimit.RetryAfter != 45*time.Second {
			t.Fatalf("got %v", err)
		}
		if msg := e.Error(); !strings.Contains(msg, "retry in 45s") {
			t.Errorf("message = %q", msg)
		}
	})
	t.Run("secondary rate limit", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		_, err := (&Client{BaseURL: srv.URL, HTTP: srv.Client()}).Fetch(context.Background(), Ref{"o", "r", 1, false}, nil)
		var e *Error
		if !errors.As(err, &e) || e.RateLimit == nil || e.RateLimit.RetryAfter != time.Minute || !e.RateLimit.Reset.IsZero() {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("not found", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"Not Found"}`)
		}))
		defer srv.Close()
		_, err := (&Client{BaseURL: srv.URL, HTTP: srv.Client()}).Fetch(context.Background(), Ref{"o", "r", 1, false}, nil)
		var e *Error
		if !errors.As(err, &e) || e.StatusCode != 404 || e.RateLimit != nil || e.Error() != "GitHub API returned 404 Not Found: Not Found" {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("garbage body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<html>\x1b[31m") }))
		defer srv.Close()
		_, err := (&Client{BaseURL: srv.URL, HTTP: srv.Client()}).Fetch(context.Background(), Ref{"o", "r", 1, false}, nil)
		var e *Error
		if !errors.As(err, &e) || !strings.Contains(err.Error(), "unexpected GitHub response") || strings.Contains(err.Error(), "\x1b") {
			t.Fatalf("got %q", err)
		}
	})
	t.Run("network", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		srv.Close()
		_, err := (&Client{BaseURL: srv.URL, HTTP: &http.Client{}}).Fetch(context.Background(), Ref{"o", "r", 1, false}, nil)
		var e *Error
		if !errors.As(err, &e) || e.StatusCode != 0 || !strings.Contains(err.Error(), "GitHub request failed") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestGitHubRequestsStayOnAPIOrigin(t *testing.T) {
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request escaped the GitHub API origin")
	}))
	defer dest.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusTemporaryRedirect)
	}))
	defer api.Close()
	client := &Client{BaseURL: api.URL, HTTP: api.Client(), Token: "fake"}
	for _, target := range []string{dest.URL, "/redirect"} {
		if response, err := client.get(context.Background(), target); err == nil {
			response.Body.Close()
			t.Errorf("accepted %q", target)
		}
	}
}

func TestResolveToken(t *testing.T) {
	ctx := context.Background()
	t.Run("GITHUB_TOKEN wins and gh is not consulted", func(t *testing.T) {
		t.Setenv("GITHUB_TOKEN", " env-token ")
		installFakeGH(t, "gh-token", false)
		if got := ResolveToken(ctx); got != "env-token" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("falls back to gh", func(t *testing.T) {
		t.Setenv("GITHUB_TOKEN", "")
		installFakeGH(t, "gh-token\n", false)
		if got := ResolveToken(ctx); got != "gh-token" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("gh never sees the resume token", func(t *testing.T) {
		t.Setenv("GITHUB_TOKEN", "")
		t.Setenv("OSC7577_TOKEN", "secret-token")
		installFakeGH(t, "", true)
		if got := ResolveToken(ctx); got != "clean" {
			t.Fatalf("gh saw OSC7577_TOKEN (got %q)", got)
		}
	})
	t.Run("no gh installed", func(t *testing.T) {
		t.Setenv("GITHUB_TOKEN", "")
		t.Setenv("PATH", t.TempDir())
		if got := ResolveToken(ctx); got != "" {
			t.Fatalf("got %q", got)
		}
	})
}

// installFakeGH puts a `gh` script first on PATH that prints token.
func installFakeGH(t *testing.T, token string, checkEnv bool) {
	t.Helper()
	script := "#!/bin/sh\nprintf '%s'" + token + "\n"
	if checkEnv {
		script = "#!/bin/sh\nif [ -n \"$OSC7577_TOKEN\" ]; then printf leaked; else printf clean; fi\n"
	}
	path := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(path)+string(os.PathListSeparator)+os.Getenv("PATH"))
}
