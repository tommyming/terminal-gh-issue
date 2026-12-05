// Package llm streams a triage from an OpenAI-compatible endpoint (OpenAI,
// OpenRouter, Gemini, Ollama, …) or from Anthropic's Messages API.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tommyming/terminal-gh-issue/internal/config"
	"github.com/tommyming/terminal-gh-issue/internal/gh"
)

// Kind classifies an Error.
type Kind int

const (
	Auth      Kind = iota + 1 // a missing or rejected credential: the user must act
	RateLimit                 // the provider is overloaded; retry later
	HTTP                      // any other unsuccessful response
	Network                   // the request never completed
	Protocol                  // the response could not be understood
)

// Error is a failed completion.
type Error struct {
	Kind   Kind
	Status int    // HTTP status, 0 when there was no response
	Msg    string // the provider's own words, when it sent any
}

func (e *Error) Error() string {
	switch {
	case e.Status != 0 && e.Msg != "":
		return fmt.Sprintf("LLM provider returned %d %s: %s", e.Status, http.StatusText(e.Status), e.Msg)
	case e.Status != 0:
		return fmt.Sprintf("LLM provider returned %d %s", e.Status, http.StatusText(e.Status))
	}
	return e.Msg
}

// NotConfiguredError says AI triage cannot start until the user changes the
// configuration. It is not a provider failure.
type NotConfiguredError struct{ Reason string }

func (e NotConfiguredError) Error() string { return e.Reason }

const (
	ollamaURL     = "http://localhost:11434/v1"
	anthropicVer  = "2023-06-01"
	maxTokens     = 4096
	headerTimeout = 60 * time.Second // to first byte; the stream itself may take minutes
)

// anthropicURL is a variable so tests can point Anthropic requests at an
// httptest server without accepting cfg.BaseURL for Anthropic.
var anthropicURL = "https://api.anthropic.com/v1/messages"

// httpClient waits at most headerTimeout for the first byte; the stream
// itself may take minutes.
var httpClient = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = headerTimeout
	return &http.Client{
		Transport: t,
		// Neither credentials nor the issue text should follow an endpoint's redirect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}()

func baseURL(cfg config.LLM) string {
	if b := strings.TrimSpace(cfg.BaseURL); b != "" {
		return b
	}
	return ollamaURL
}

// Check reports why AI triage cannot run with cfg, or nil. A missing API key
// is fine for a loopback endpoint such as Ollama, which ignores it.
func Check(cfg config.LLM) error {
	p := cfg.ProviderName()
	base := strings.TrimSpace(cfg.BaseURL)
	key := strings.TrimSpace(cfg.APIKey)
	switch {
	case strings.TrimSpace(cfg.Provider) == "" && strings.TrimSpace(cfg.Model) == "" && key == "" && base == "":
		return NotConfiguredError{"no [llm] section in the config file"}
	case p != "openai" && p != "anthropic":
		return NotConfiguredError{fmt.Sprintf("unknown provider %q: use \"openai\" or \"anthropic\"", cfg.Provider)}
	case p == "anthropic" && base != "":
		return NotConfiguredError{`base_url is only used with provider = "openai"; remove base_url for anthropic`}
	case p == "openai" && base != "" && !validBaseURL(base):
		return NotConfiguredError{fmt.Sprintf("invalid base_url %q: use an http:// or https:// URL", cfg.BaseURL)}
	case strings.TrimSpace(cfg.Model) == "":
		return NotConfiguredError{`no model set: add model = "…" to [llm]`}
	case p == "openai" && base == "" && key != "":
		return NotConfiguredError{`no base_url set for openai: set base_url (for example, https://api.openai.com/v1 or http://localhost:11434/v1)`}
	case key == "" && !(p == "openai" && config.IsLoopbackURL(baseURL(cfg))):
		return NotConfiguredError{fmt.Sprintf("no API key for %s: set %s or api_key in the config file", p, config.KeyEnv(p))}
	}
	return nil
}

func validBaseURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

// Event is one step of a streamed completion. Text is a piece of Markdown;
// Err ends the stream with a failure; Done ends it successfully. Exactly one
// of Done or Err is sent last, then the channel closes.
type Event struct {
	Text string
	Err  error
	Done bool
}

// Stream sends one completion request and returns the channel its answer
// arrives on, or an error when the request itself failed.
func Stream(ctx context.Context, cfg config.LLM, system, user string) (<-chan Event, error) {
	if err := Check(cfg); err != nil {
		return nil, err
	}
	req, err := request(ctx, cfg, system, user)
	if err != nil {
		return nil, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, &Error{Kind: Network, Msg: "could not reach " + req.URL.Host + ": " + gh.Sanitize(err.Error())}
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, responseError(resp)
	}
	if isJSONContentType(resp.Header.Get("Content-Type")) {
		defer resp.Body.Close()
		return nil, jsonBodyError(resp.Body)
	}

	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		emit := func(ev Event) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		var err error
		if cfg.ProviderName() == "anthropic" {
			err = readAnthropic(resp.Body, emit)
		} else {
			err = readOpenAI(resp.Body, emit)
		}
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				err = &Error{Kind: Network, Msg: "the LLM request timed out"}
			}
			// Deliver the terminal error even if ctx expired (for example,
			// timeout) when the channel has room; never block a dead reader.
			select {
			case ch <- Event{Err: err}:
			default:
				if ctx.Err() == nil {
					emit(Event{Err: err})
				}
			}
		} else {
			emit(Event{Done: true})
		}
	}()
	return ch, nil
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func request(ctx context.Context, cfg config.LLM, system, user string) (*http.Request, error) {
	var u string
	var body any
	messages := []message{{"system", system}, {"user", user}}
	if cfg.ProviderName() == "anthropic" {
		u = anthropicURL
		body = struct {
			Model     string    `json:"model"`
			MaxTokens int       `json:"max_tokens"`
			Stream    bool      `json:"stream"`
			System    string    `json:"system"`
			Messages  []message `json:"messages"`
		}{cfg.Model, maxTokens, true, system, messages[1:]}
	} else {
		u = strings.TrimRight(baseURL(cfg), "/") + "/chat/completions"
		body = struct {
			Model    string    `json:"model"`
			Stream   bool      `json:"stream"`
			Messages []message `json:"messages"`
		}{cfg.Model, true, messages}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, &Error{Kind: Protocol, Msg: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(payload))
	if err != nil {
		return nil, &Error{Kind: Protocol, Msg: gh.Sanitize(err.Error())}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "gh-triage")
	if cfg.ProviderName() == "anthropic" {
		req.Header.Set("x-api-key", cfg.APIKey)
		req.Header.Set("anthropic-version", anthropicVer)
	} else if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	return req, nil
}

type apiError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

// errorFrom classifies an error object from the wire.
func errorFrom(e apiError, status int) *Error {
	kind := HTTP // mid-stream: only the body's type/code says what went wrong
	code, _ := e.Code.(string)
	for _, tag := range []string{e.Type, code} {
		switch tag {
		case "authentication_error", "permission_error", "invalid_api_key":
			kind = Auth
		case "overloaded_error", "rate_limit_error", "rate_limit_exceeded", "insufficient_quota":
			kind = RateLimit
		}
	}
	if status != 0 { // with an HTTP status, the status wins
		kind = HTTP
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			kind = Auth
		}
		if status == http.StatusTooManyRequests {
			kind = RateLimit
		}
	}
	return &Error{Kind: kind, Status: status, Msg: gh.Sanitize(e.Message)}
}

func responseError(resp *http.Response) *Error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var body struct {
		Error *apiError `json:"error"`
	}
	if json.Unmarshal(data, &body) == nil && body.Error != nil {
		return errorFrom(*body.Error, resp.StatusCode)
	}
	e := &Error{Kind: HTTP, Status: resp.StatusCode, Msg: truncate(gh.Sanitize(strings.TrimSpace(string(data))), 200)}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		e.Kind = Auth
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		e.Kind = RateLimit
	}
	return e
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func isJSONContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = strings.TrimSpace(ct[:i])
	}
	return ct == "application/json" || strings.HasSuffix(ct, "+json")
}

func jsonBodyError(r io.Reader) *Error {
	data, _ := io.ReadAll(io.LimitReader(r, 64<<10))
	if e := parseAPIError(data); e != nil {
		return e
	}
	return &Error{Kind: Protocol, Msg: "unexpected JSON response from the LLM: " + truncate(gh.Sanitize(strings.TrimSpace(string(data))), 200)}
}

func parseAPIError(data []byte) *Error {
	var body struct {
		Error *apiError `json:"error"`
	}
	if json.Unmarshal(data, &body) == nil && body.Error != nil {
		return errorFrom(*body.Error, 0)
	}
	return nil
}

const (
	truncatedNote     = "\n\n> *Note: output was truncated because the model hit its token limit.*\n"
	contentFilterNote = "\n\n> *Note: output stopped early due to the provider's content filter.*\n"
)

var errStop = errors.New("stop")

// readOpenAI turns an OpenAI-compatible SSE stream into events.
func readOpenAI(r io.Reader, emit func(Event) bool) error {
	done := false
	finishReason := ""
	err := sse(r, func(data string) error {
		if strings.TrimSpace(data) == "[DONE]" {
			done = true
			return errStop
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Error *apiError `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return &Error{Kind: Protocol, Msg: "unreadable chunk from the LLM: " + gh.Sanitize(err.Error())}
		}
		if chunk.Error != nil {
			return errorFrom(*chunk.Error, 0)
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" && !emit(Event{Text: c.Delta.Content}) {
				return errStop
			}
			if c.FinishReason != nil && *c.FinishReason != "" {
				done = true
				finishReason = *c.FinishReason
			}
		}
		if done {
			switch finishReason {
			case "length":
				emit(Event{Text: truncatedNote})
			case "content_filter":
				emit(Event{Text: contentFilterNote})
			}
			return errStop
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return err
	}
	if !done {
		return &Error{Kind: Protocol, Msg: "the LLM stream ended before it was complete"}
	}
	return nil
}

// readAnthropic turns a Messages API SSE stream into events.
func readAnthropic(r io.Reader, emit func(Event) bool) error {
	done := false
	stopReason := ""
	err := sse(r, func(data string) error {
		var v struct {
			Type  string `json:"type"`
			Delta struct {
				Type       string `json:"type"`
				Text       string `json:"text"`
				StopReason string `json:"stop_reason"`
			} `json:"delta"`
			Error *apiError `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &v); err != nil {
			return &Error{Kind: Protocol, Msg: "unreadable event from the LLM: " + gh.Sanitize(err.Error())}
		}
		switch v.Type {
		case "content_block_delta":
			if v.Delta.Type == "text_delta" && v.Delta.Text != "" && !emit(Event{Text: v.Delta.Text}) {
				return errStop
			}
		case "message_delta":
			if v.Delta.StopReason != "" {
				stopReason = v.Delta.StopReason
			}
		case "error":
			if v.Error != nil {
				return errorFrom(*v.Error, 0)
			}
			return &Error{Kind: HTTP, Msg: "the LLM reported an error without a message"}
		case "message_stop":
			if stopReason == "max_tokens" {
				emit(Event{Text: truncatedNote})
			}
			done = true
			return errStop
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return err
	}
	if !done {
		return &Error{Kind: Protocol, Msg: "the LLM stream ended before it was complete"}
	}
	return nil
}

// sse calls fn with the data of every event in a Server-Sent Events stream.
// fn stops the stream by returning an error.
func sse(r io.Reader, fn func(data string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	var data []string
	var raw strings.Builder
	seenEvent := false
	flush := func() error {
		if len(data) == 0 {
			return nil
		}
		seenEvent = true
		err := fn(strings.Join(data, "\n"))
		data = nil
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return err
			}
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(line[len("data:"):], " "))
		case !seenEvent && !strings.HasPrefix(line, ":") && raw.Len() < 64<<10:
			raw.WriteString(line)
			raw.WriteByte('\n')
		}
	}
	if err := sc.Err(); err != nil {
		return &Error{Kind: Network, Msg: "the LLM stream broke off: " + gh.Sanitize(err.Error())}
	}
	if err := flush(); err != nil {
		return err
	}
	if !seenEvent && raw.Len() > 0 {
		if e := parseAPIError([]byte(raw.String())); e != nil {
			return e
		}
	}
	return nil
}
