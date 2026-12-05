package gh

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tommyming/terminal-gh-issue/internal/resume"
)

// DefaultBaseURL is the public GitHub API.
const DefaultBaseURL = "https://api.github.com"

// Client talks to the GitHub REST API with GET requests only.
type Client struct {
	BaseURL string // API root, without a trailing slash
	Token   string // optional; sent as a Bearer token
	HTTP    *http.Client
}

// New returns a client for the public GitHub API.
func New(ctx context.Context) *Client {
	return &Client{
		BaseURL: DefaultBaseURL,
		Token:   ResolveToken(ctx),
		HTTP:    &http.Client{Timeout: 30 * time.Second},
	}
}

// ResolveToken returns the GitHub token to use, or "" for unauthenticated
// requests (60 per hour). GITHUB_TOKEN wins; otherwise the logged-in gh CLI
// is asked, with a short timeout and any failure ignored.
func ResolveToken(ctx context.Context) string {
	if t := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); t != "" {
		return t
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com")
	cmd.Env = resume.ChildEnv()
	cmd.WaitDelay = time.Second // never hang on a helper that keeps the pipe open
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Issue is an issue or pull request with its whole conversation.
type Issue struct {
	Ref       Ref
	Title     string
	State     string // "open" or "closed"
	Merged    bool   // the pull request was merged
	Author    string
	CreatedAt time.Time
	ClosedAt  time.Time // zero while open
	Labels    []string
	Body      string
	URL       string // canonical web URL
	Comments          []Comment
	Timeline          []Event
	CommentsTruncated bool // pagination stopped at maxPages
	TimelineTruncated bool // pagination stopped at maxPages
}

type Comment struct {
	Author    string
	CreatedAt time.Time
	Body      string
	URL       string // comment permalink, "" if GitHub sent none
}

// Event is one timeline entry shown between the comments.
type Event struct {
	Kind   string // the GitHub event name
	Actor  string
	At     time.Time
	Label  string    // labeled, unlabeled
	Commit string    // referenced: short commit SHA
	Source *CrossRef // cross-referenced
}

// CrossRef is the issue or pull request a cross-referenced event points at.
type CrossRef struct {
	Repo   string // "owner/repo"
	Title  string
	Number int
	IsPR   bool
	URL    string
}

// Fetch gets the issue or pull request, its conversation comments and its
// timeline: three request groups, more when GitHub paginates. done is called
// after each group completes.
func (c *Client) Fetch(ctx context.Context, ref Ref, done func(completed, total int)) (*Issue, error) {
	if done == nil {
		done = func(int, int) {}
	}
	base := fmt.Sprintf("/repos/%s/%s/issues/%d", ref.Owner, ref.Repo, ref.Number)
	var raw apiIssue
	if err := c.getJSON(ctx, base, &raw); err != nil {
		return nil, err
	}
	done(1, 3)

	issue := raw.issue(ref)
	// Use the canonical repo/number after any redirect (transferred issue or renamed repo).
	canonBase := fmt.Sprintf("/repos/%s/%s/issues/%d", issue.Ref.Owner, issue.Ref.Repo, issue.Ref.Number)
	trunc, err := c.eachPage(ctx, canonBase+"/comments?per_page=100", func(p json.RawMessage) error {
		var a apiComment
		if err := json.Unmarshal(p, &a); err != nil {
			return err
		}
		issue.Comments = append(issue.Comments, a.comment())
		return nil
	})
	if err != nil {
		return nil, err
	}
	issue.CommentsTruncated = trunc
	done(2, 3)

	trunc, err = c.eachPage(ctx, canonBase+"/timeline?per_page=100", func(p json.RawMessage) error {
		var a apiEvent
		if err := json.Unmarshal(p, &a); err != nil {
			return err
		}
		if ev, ok := a.event(); ok {
			issue.Timeline = append(issue.Timeline, ev)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	issue.TimelineTruncated = trunc
	done(3, 3)
	return issue, nil
}

// Error is a failed GitHub API request.
type Error struct {
	StatusCode int    // 0 when no response arrived
	Message    string // GitHub's message, or the transport error
	RateLimit  *RateLimit
}

// RateLimit says when GitHub will accept requests again.
type RateLimit struct {
	Reset         time.Time     // when the window resets, if GitHub said
	RetryAfter    time.Duration // how long to wait, if GitHub said
	Authenticated bool          // the request already carried a token
}

func (e *Error) Error() string {
	switch {
	case e.RateLimit != nil:
		return "GitHub rate limit exceeded" + e.RateLimit.hint()
	case e.StatusCode == 0:
		return "GitHub request failed: " + e.Message
	case e.Message != "":
		return fmt.Sprintf("GitHub API returned %d %s: %s", e.StatusCode, http.StatusText(e.StatusCode), e.Message)
	default:
		return fmt.Sprintf("GitHub API returned %d %s", e.StatusCode, http.StatusText(e.StatusCode))
	}
}

func (r RateLimit) hint() string {
	advice := ". Set GITHUB_TOKEN for 5,000 requests per hour"
	if r.Authenticated {
		advice = ". Wait for the rate limit window to reset"
	}
	switch {
	case !r.Reset.IsZero():
		return fmt.Sprintf("; it resets at %s%s", r.Reset.Local().Format("15:04"), advice)
	case r.RetryAfter > 0:
		return fmt.Sprintf("; retry in %s%s", r.RetryAfter.Round(time.Second), advice)
	}
	return advice
}

// get performs one GET and returns the body of a 200 response.
func (c *Client) get(ctx context.Context, u string) (*http.Response, error) {
	if !strings.HasPrefix(u, "http") {
		u = c.BaseURL + u
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &Error{Message: Sanitize(err.Error())}
	}
	base, err := url.Parse(c.BaseURL)
	if err != nil || !sameOrigin(req.URL, base) {
		return nil, &Error{Message: "GitHub response points outside the API host"}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "gh-triage")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	client := *c.HTTP
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if !sameOrigin(next.URL, base) || len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &Error{Message: Sanitize(err.Error())}
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	return nil, responseError(resp, c.Token != "")
}

func sameOrigin(u, base *url.URL) bool {
	return u.User == nil && u.Scheme == base.Scheme && strings.EqualFold(u.Host, base.Host)
}

const maxResponseBytes = 16 << 20 // 16 MiB per GitHub API response

// maxPages caps comment and timeline pagination (20 * 100 = 2,000 items) so a
// huge thread cannot exhaust an unauthenticated rate limit in one load.
var maxPages = 20

func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	resp, err := c.get(ctx, u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(v); err != nil {
		return &Error{Message: "unexpected GitHub response: " + Sanitize(err.Error())}
	}
	return nil
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// eachPage GETs a list endpoint and every page after it up to maxPages,
// calling fn with each raw element. It reports whether additional pages were
// skipped because of maxPages.
func (c *Client) eachPage(ctx context.Context, u string, fn func(json.RawMessage) error) (bool, error) {
	seen := map[string]bool{}
	pages := 0
	for u != "" {
		if pages >= maxPages {
			return true, nil
		}
		if seen[u] {
			return false, &Error{Message: "GitHub pagination repeated a page"}
		}
		seen[u] = true
		pages++
		resp, err := c.get(ctx, u)
		if err != nil {
			return false, err
		}
		var page []json.RawMessage
		err = json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&page)
		next := ""
		if m := nextLink.FindStringSubmatch(resp.Header.Get("Link")); m != nil {
			next = m[1]
		}
		resp.Body.Close()
		if err != nil {
			return false, &Error{Message: "unexpected GitHub response: " + Sanitize(err.Error())}
		}
		for _, item := range page {
			if err := fn(item); err != nil {
				return false, err
			}
		}
		u = next
	}
	return false, nil
}

// responseError turns a non-200 response into an Error.
func responseError(resp *http.Response, authenticated bool) *Error {
	e := &Error{StatusCode: resp.StatusCode}
	var body struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err == nil {
		e.Message = Sanitize(body.Message)
	}
	e.RateLimit = rateLimit(resp, authenticated)
	return e
}

// rateLimit reports whether GitHub refused the request for rate limiting: a
// 429, or a 403 with no requests left in the current window. GitHub sends
// x-ratelimit-reset for the primary limit and Retry-After for the secondary one.
func rateLimit(resp *http.Response, authenticated bool) *RateLimit {
	remaining := resp.Header.Get("X-RateLimit-Remaining")
	if !(resp.StatusCode == http.StatusTooManyRequests ||
		(resp.StatusCode == http.StatusForbidden && (remaining == "0" || resp.Header.Get("Retry-After") != ""))) {
		return nil
	}
	rl := &RateLimit{Authenticated: authenticated}
	if secs, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && secs > 0 {
		rl.Reset = time.Unix(secs, 0)
	}
	if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs > 0 {
		rl.RetryAfter = time.Duration(secs) * time.Second
	}
	return rl
}

// webURL returns s if it is an http(s) URL, else fallback.
func webURL(s, fallback string) string {
	u, err := url.Parse(Sanitize(s))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fallback
	}
	return u.String()
}

type apiUser struct {
	Login string `json:"login"`
}

type apiIssue struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	Body      string     `json:"body"`
	User      *apiUser   `json:"user"`
	CreatedAt time.Time  `json:"created_at"`
	ClosedAt  *time.Time `json:"closed_at"`
	Labels    []struct {
		Name string `json:"name"`
	} `json:"labels"`
	HTMLURL     string `json:"html_url"`
	PullRequest *struct {
		MergedAt *time.Time `json:"merged_at"`
	} `json:"pull_request"`
}

func (a apiIssue) issue(ref Ref) *Issue {
	canonURL := webURL(a.HTMLURL, ref.URL())
	if parsed, err := ParseURL(canonURL); err == nil {
		ref = parsed
	} else if a.Number > 0 {
		ref.Number = a.Number
	}
	iss := &Issue{
		Ref:       ref,
		Title:     Sanitize(a.Title),
		State:     Sanitize(a.State),
		Body:      Sanitize(a.Body),
		CreatedAt: a.CreatedAt,
		URL:       canonURL,
	}
	if a.User != nil {
		iss.Author = Sanitize(a.User.Login)
	}
	if a.ClosedAt != nil {
		iss.ClosedAt = *a.ClosedAt
	}
	for _, l := range a.Labels {
		iss.Labels = append(iss.Labels, Sanitize(l.Name))
	}
	// GitHub serves a pull request through the issues endpoint; the
	// pull_request key is what tells them apart.
	iss.Ref.IsPR = a.PullRequest != nil
	if a.PullRequest != nil && a.PullRequest.MergedAt != nil {
		iss.Merged = true
		iss.ClosedAt = *a.PullRequest.MergedAt
	}
	return iss
}

type apiComment struct {
	User      *apiUser  `json:"user"`
	CreatedAt time.Time `json:"created_at"`
	Body      string    `json:"body"`
	HTMLURL   string    `json:"html_url"`
}

func (a apiComment) comment() Comment {
	c := Comment{CreatedAt: a.CreatedAt, Body: Sanitize(a.Body), URL: webURL(a.HTMLURL, "")}
	if a.User != nil {
		c.Author = Sanitize(a.User.Login)
	}
	return c
}

// shown lists the timeline events gh-triage displays. Everything else is
// dropped, in particular "commented", which repeats the comments.
var shown = map[string]bool{
	"cross-referenced": true,
	"referenced":       true,
	"closed":           true,
	"reopened":         true,
	"labeled":          true,
	"unlabeled":        true,
	"merged":           true,
	"connected":        true,
}

type apiEvent struct {
	Event     string    `json:"event"`
	Actor     *apiUser  `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
	Label     *struct {
		Name string `json:"name"`
	} `json:"label"`
	CommitID string `json:"commit_id"`
	Source   *struct {
		Issue struct {
			Number        int             `json:"number"`
			Title         string          `json:"title"`
			HTMLURL       string          `json:"html_url"`
			RepositoryURL string          `json:"repository_url"`
			PullRequest   json.RawMessage `json:"pull_request"`
		} `json:"issue"`
	} `json:"source"`
}

func (a apiEvent) event() (Event, bool) {
	if !shown[a.Event] {
		return Event{}, false
	}
	e := Event{Kind: a.Event, At: a.CreatedAt}
	if a.Actor != nil {
		e.Actor = Sanitize(a.Actor.Login)
	}
	if a.Label != nil {
		e.Label = Sanitize(a.Label.Name)
	}
	e.Commit = Sanitize(a.CommitID[:min(7, len(a.CommitID))])
	if a.Source != nil {
		s := a.Source.Issue
		e.Source = &CrossRef{
			Repo:   repoName(s.RepositoryURL),
			Title:  Sanitize(s.Title),
			Number: s.Number,
			IsPR:   len(s.PullRequest) > 0 && string(s.PullRequest) != "null",
			URL:    webURL(s.HTMLURL, ""),
		}
	}
	return e, true
}

// repoName turns "https://api.github.com/repos/owner/repo" into "owner/repo".
func repoName(apiURL string) string {
	parts := strings.Split(strings.TrimSuffix(apiURL, "/"), "/")
	if len(parts) < 2 {
		return Sanitize(apiURL)
	}
	return Sanitize(parts[len(parts)-2] + "/" + parts[len(parts)-1])
}
