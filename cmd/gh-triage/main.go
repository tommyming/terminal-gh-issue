// Command gh-triage is a read-only terminal viewer for GitHub issues with an
// optional AI triage view. See PLAN.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	tea "charm.land/bubbletea/v2"

	"github.com/tommyming/terminal-gh-issue/internal/app"
	"github.com/tommyming/terminal-gh-issue/internal/config"
	"github.com/tommyming/terminal-gh-issue/internal/gh"
)

func main() {
	mode := flag.String("mode", "raw", "mode to open the URL in: raw (issue view) or ai (AI triage)")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), `usage: gh-triage [--mode=raw|ai] [github-issue-url]

A read-only terminal viewer for a GitHub issue or pull request, with an
optional AI triage view. Without a URL it starts with an empty input box.

AI triage reads ~/.config/gh-triage/config.toml; the issue view needs no
configuration. GITHUB_TOKEN, or the token of a logged-in gh CLI, raises the
GitHub rate limit.

`)
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() > 1 {
		flag.Usage()
		os.Exit(2)
	}
	var start app.Mode
	switch *mode {
	case "raw":
	case "ai":
		start = app.Triage
	default:
		fatalf("unknown --mode %q: use raw or ai\n", *mode)
	}

	var ref *gh.Ref
	if flag.NArg() == 1 {
		parsed, err := gh.ParseURL(flag.Arg(0))
		if err != nil {
			fatalf("%s: %q\n", err, flag.Arg(0))
		}
		ref = &parsed
	}

	cfg, cfgErr := config.Load()
	model := app.New(app.Options{
		Config: cfg, ConfigErr: cfgErr, Reload: config.Load, Mode: start, Ref: ref,
		Exe: exeName(), Dir: mustWD(),
	})
	// Bubble Tea stops on these itself; the context makes sure nothing
	// outlives it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if _, err := tea.NewProgram(model, tea.WithContext(ctx)).Run(); err != nil {
		fatalf("%v\n", err)
	}
}

// exeName is how the terminal should start gh-triage again for the Program
// Resume Protocol: by name when it is on PATH, else by its full path.
func exeName() string {
	if _, err := exec.LookPath("gh-triage"); err == nil {
		return "gh-triage"
	}
	if p, err := os.Executable(); err == nil {
		return p
	}
	return os.Args[0]
}

func mustWD() string {
	wd, err := os.Getwd()
	if err != nil {
		fatalf("cannot find the working directory: %v\n", err)
	}
	return wd
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gh-triage: "+format, args...)
	os.Exit(1)
}
