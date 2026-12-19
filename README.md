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

### From source (Go 1.26.3 or newer)

```sh
go install ./cmd/gh-triage
```

### Run

```sh
gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
rex run -- gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
```

Put the installed binary on the Rex host's `PATH`. Run `gh-triage` without a URL to paste a URL inside the app. Issue View does not require LLM configuration. GitHub authentication is optional. The app checks `GITHUB_TOKEN` first, then `gh auth token --hostname github.com`, and then uses anonymous access.

| Keys | Action |
| --- | --- |
| `Tab`, `Shift+Tab`, `Esc` | Switch focus or leave the URL input |
| `Enter`, `Ctrl+U` in input | Load the URL or clear the field |
| `1`, `2`, `t` | Open Issue View, open AI Triage, or toggle modes |
| `j` / `↑`, `k` / `↓` | Scroll up or down one line |
| `PgUp` / `PgDn`, `g` / `G` | Scroll one page up or down, or jump to top or bottom |
| `n` / `p`, `o` or `Enter` in content | Select the next or previous link, or open the selected link |
| `m`, `y` | Toggle mouse capture or copy the issue URL |
| `r`, `q`, `Ctrl+C` | Rerun AI Triage or quit |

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
- For Anthropic, set `provider = "anthropic"` and `model`, omit `base_url`, and export `ANTHROPIC_API_KEY`.
- To override file settings, set `LLM_PROVIDER`, `LLM_BASE_URL`, or `LLM_MODEL` in the environment.

Environment values override file settings. Configure only endpoints that you trust to receive the selected API key. Press `r` in AI Triage to reload settings and retry.

Entering AI Triage or starting with `--mode=ai <url>` sends issue content, comments, and timeline entries to the configured provider. This can include private content if your GitHub token can read it. The app retains results in memory only.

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
go test -race ./...
```

Tests use mock providers and verify the terminal output. See [PLAN.md](PLAN.md#9-implementation-and-verification-notes) for live Rex coverage and remaining manual checks.
