// Package gh reads issues, pull requests, comments and timeline events from
// the GitHub REST API. It only ever issues GET requests.
package gh

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Ref identifies one issue or pull request on github.com.
type Ref struct {
	Owner, Repo string
	Number      int
	IsPR        bool
}

var (
	// ErrNotGitHub is returned for an issue URL on a host other than github.com.
	ErrNotGitHub = errors.New("only github.com issue and pull request URLs are supported")
	// ErrMalformed is returned for text that is not an issue or pull request URL.
	ErrMalformed = errors.New("not a GitHub issue or pull request URL")
)

// Scheme and "www." are optional, PR URLs may include tab subpaths
// ("/files", "/commits", "/checks"), the path may continue with "/", query, or
// fragment, and the host is case-insensitive.
var (
	issueURL = regexp.MustCompile(`^(?i:https?://)?(?i:www\.)?(?i:github\.com)/([A-Za-z0-9-]+)/([A-Za-z0-9._-]+)/(?i:(issues|pull))/([1-9][0-9]*)(?i:(/(?:files|checks|commits(?:/[0-9a-fA-F]{7,40})?))?)?/?(?:[?#][^\s]*)?$`)
	anyHost  = regexp.MustCompile(`^(?i:https?://)?([^\s/?#]+)/(?:[^\s/?#]+/)+(?i:(?:issues|pull|merge_requests))/[0-9]+`)
)

// ParseURL extracts the issue or pull request a URL refers to.
func ParseURL(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	m := issueURL.FindStringSubmatch(s)
	if m == nil {
		if h := anyHost.FindStringSubmatch(s); h != nil {
			host := strings.ToLower(h[1])
			if i := strings.IndexByte(host, ':'); i >= 0 {
				host = host[:i]
			}
			if host != "github.com" && host != "www.github.com" {
				return Ref{}, ErrNotGitHub
			}
		}
		return Ref{}, ErrMalformed
	}
	isPR := strings.EqualFold(m[3], "pull")
	if !isPR && m[5] != "" {
		return Ref{}, ErrMalformed
	}
	n, err := strconv.Atoi(m[4])
	if err != nil || m[2] == "." || m[2] == ".." {
		return Ref{}, ErrMalformed
	}
	return Ref{Owner: m[1], Repo: m[2], Number: n, IsPR: isPR}, nil
}

// Short is "owner/repo#123", the form used in status messages.
func (r Ref) Short() string { return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number) }

// URL is the canonical web URL of the issue or pull request.
func (r Ref) URL() string {
	kind := "issues"
	if r.IsPR {
		kind = "pull"
	}
	return fmt.Sprintf("https://github.com/%s/%s/%s/%d", r.Owner, r.Repo, kind, r.Number)
}
