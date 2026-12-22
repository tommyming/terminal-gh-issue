# gh-triage

`gh-triage` is a read-only terminal viewer for GitHub.com issues and pull requests. It includes optional AI triage and Rex terminal integration.

## Install and run

See the [installation guide](INSTALL.md) for release archives, upgrades, Rex setup, and troubleshooting.

### Homebrew (macOS and Linux)

Add this repository as a tap. Then install the prebuilt release binary. This method does not require Go.

```sh
brew tap tommyming/terminal-gh-issue https://github.com/tommyming/terminal-gh-issue
brew install tommyming/terminal-gh-issue/gh-triage
```

Use `--HEAD` to build the latest `main` branch from source. That option requires Go.

- To upgrade, run `brew update && brew upgrade tommyming/terminal-gh-issue/gh-triage`.
- To remove `gh-triage`, run `brew uninstall gh-triage`.

### Go (1.26.3 or newer)

Install the latest release with Go:

```sh
go install github.com/tommyming/terminal-gh-issue/cmd/gh-triage@latest
```

From a local checkout, run `go install ./cmd/gh-triage`.

### Run

```sh
gh-triage [--mode=raw|ai] [url]
gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
rex run -- gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
```

Put the installed binary on the Rex host's `PATH`. Run `gh-triage` without a URL to paste a URL inside the app. The input accepts URLs without a scheme (such as `github.com/owner/repo/issues/123`), pull request subpaths (`/files`, `/commits`, `/checks`), and bracketed paste. Issue View does not require LLM configuration. GitHub authentication is optional. The app checks `GITHUB_TOKEN` first, then `gh auth token --hostname github.com`, and then uses anonymous access.

While the URL input has focus, most keys type into the field. The rows that also work there say so.

| Keys | Action |
| --- | --- |
| `Tab`, `Shift+Tab`, `Esc` | Switch focus, leave the URL input, or clear link selection |
| `Enter`, `Ctrl+U` in input | Load the URL or clear the field |
| `1`, `2`, `t` | Open Issue View, open AI Triage, or toggle modes |
| `j` / `↓`, `k` / `↑` | Scroll down or up one line |
| `PgUp`, `PgDn` or `Space`, `g` or `Home`, `G` or `End` | Scroll one page up, one page down, or jump to the top or the bottom |
| `n` / `p`, `o` or `Enter` in content | Select the next or previous link, or open the selected link |
| `m`, `y` | Toggle mouse capture or copy the issue URL |
| `r`, `q`, `Ctrl+C` | Rerun AI Triage or quit. `Ctrl+C` also quits from the input |

When mouse capture is on, the mouse wheel scrolls the view. Clicks open links in the host's system browser. On a remote or headless host, press `m` to disable mouse capture. When mouse capture is off, use the terminal client's OSC 8 links, Rex's native selection, or Copy Mode (`Shift+Cmd+C` on macOS). Press `y` to send an OSC 52 clipboard write. Whether the clipboard receives the text depends on the terminal settings.

## Optional AI triage

Create `~/.config/gh-triage/config.toml` (or `$XDG_CONFIG_HOME/gh-triage/config.toml`):

```toml
[llm]
provider = "openai"
base_url = "http://localhost:11434/v1"
model = "llama3.2"  # use a model already installed on this Ollama host
```

- For an OpenAI-compatible service, set `base_url` and `model`, and export `LLM_API_KEY` or `OPENAI_API_KEY`.
- Local loopback OpenAI-compatible endpoints, such as `localhost`, `127.0.0.1`, and `::1`, require no API key. The app never sends `OPENAI_API_KEY` from the environment to them. An explicit `LLM_API_KEY` or `api_key` is still sent. Without `base_url`, the endpoint is `http://localhost:11434/v1`, and AI Triage refuses to start while an API key is set.
- For Anthropic, set `provider = "anthropic"` and `model`, omit `base_url`, and export `ANTHROPIC_API_KEY`.
- To override file settings, set `LLM_PROVIDER`, `LLM_BASE_URL`, or `LLM_MODEL` in the environment.

Environment values override file settings. Configure only endpoints that you trust to receive the selected API key. Press `r` in AI Triage to reload settings and retry.

Entering AI Triage or starting with `--mode=ai <url>` sends issue content, comments, and timeline entries to the configured provider. This can include private content if your GitHub token can read it. The app retains results in memory only.

## Limits and safety

- Issue View shows the description and the conversation comments, plus eight kinds of timeline event: cross-referenced, referenced, closed, reopened, labeled, unlabeled, merged, and connected. Pull request review comments, reviews, commits, and file diffs are not shown. Images are not displayed, but their alt text and URL are.
- GitHub requests stop after 20 pages per list (up to 2,000 comments and 2,000 timeline items). When later pages are skipped, both Issue View and AI Triage display a partial-history warning.
- AI Triage trims long threads to 60,000 characters while keeping early and late comments. Its prompt keeps at most 100 timeline events. It reports omitted comments and events separately from missing GitHub pages.
- The app strips terminal control sequences from GitHub and model output before rendering.
- Only `http://` and `https://` links are clickable. In AI Triage, only links present in the fetched issue are clickable.

## Optional Rex restart restore

Rex requires an opt-in [trust rule](https://www.superlogical.com/rex/docs/customize/resume-rules) to relaunch the app after a server restart. For example, this Rex `init.lua` rule allows one public PR to reopen in Issue View from one directory:

```lua
rex.set("resume.trust.gh-triage", {
  command = {
    "gh-triage", "--mode=raw",
    "https://github.com/charmbracelet/bubbletea/pull/1845",
  },
  dir = "~/code/terminal-gh-issue",
})
```

Match the program name or absolute path shown by `rex block call -b <block> program_resume_records`. Without a matching rule, Rex restores the pane and does not relaunch the app. An AI-mode rule can cause a new provider request after a restart. The example permits only `raw`. Quitting the app normally clears its resume record.

## Verify

```sh
go vet ./...
go test -race -count=1 -timeout 45s ./...
CGO_ENABLED=0 go build -o gh-triage ./cmd/gh-triage
```

Tests use mock providers and verify the terminal output. See [PLAN.md](PLAN.md#9-implementation-and-verification-notes) for live Rex coverage and remaining manual checks.
