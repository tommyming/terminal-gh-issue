# gh-triage

A read-only terminal viewer for GitHub.com issues and pull requests, with optional AI triage and native Rex terminal integration.

## Install and run

See the [installation guide](INSTALL.md) for prerequisites, upgrades, Rex setup, and troubleshooting. To install from this checkout with Go 1.26.3 or newer:

```sh
go install ./cmd/gh-triage
gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
rex run -- gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
```

Make sure the installed binary is on the Rex host's `PATH`. Run `gh-triage` without a URL to paste one inside the app. Issue View needs no LLM configuration. GitHub authentication is optional: the app uses `GITHUB_TOKEN`, then `gh auth token --hostname github.com`, then anonymous access.

| Keys | Action |
| --- | --- |
| `Tab`, `Shift+Tab`, `Esc` | Switch focus or leave the URL input |
| `Enter`, `Ctrl+U` in input | Load the URL or clear the field |
| `1`, `2`, `t` | Issue View, AI Triage, or toggle |
| `j` / `↑`, `k` / `↓` | Scroll up or down one line |
| `PgUp` / `PgDn`, `g` / `G` | Page up/down or jump to top/bottom |
| `n` / `p`, `o` or `Enter` in content | Select next/previous link or open the selection |
| `m`, `y` | Toggle mouse capture or copy the issue URL |
| `r`, `q`, `Ctrl+C` | Rerun triage in Mode 2 or quit |

With mouse capture on, the wheel scrolls and clicks open links through the system browser on the app's host. On a remote or headless host, turn capture off with `m` and use the terminal client's OSC 8 links instead. With capture off, use Rex's native selection or Copy Mode (`Shift+Cmd+C` on Mac). `y` sends an OSC 52 clipboard write; whether it lands depends on the terminal's settings.

## Optional AI triage

Create `~/.config/gh-triage/config.toml` (or `$XDG_CONFIG_HOME/gh-triage/config.toml`):

```toml
[llm]
provider = "openai"
base_url = "http://localhost:11434/v1"
model = "llama3.2"  # use a model already installed on this Ollama host
```

For an OpenAI-compatible service, set its API base URL and model, and export `LLM_API_KEY` or `OPENAI_API_KEY`. For Anthropic, use `provider = "anthropic"`, set `model`, omit `base_url`, and export `ANTHROPIC_API_KEY`. The app also accepts `LLM_PROVIDER`, `LLM_BASE_URL` and `LLM_MODEL`. Environment values override file settings; only configure endpoints you trust to receive the selected key. Press `r` in the triage view to reload settings and retry.

Entering AI Triage or starting with `--mode=ai <url>` sends issue content, comments and timeline entries to the configured provider. This can include private content if your GitHub token can read it. The app retains results in memory only.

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

Match the program name or absolute path shown by `rex block call -b <block> program_resume_records`. Without a matching rule, Rex restores the pane but doesn't relaunch the viewer. An AI-mode rule can cause a new provider request after a restart; the example deliberately permits only `raw`. Quitting the viewer normally clears its resume record.

## Verify

```sh
go vet ./...
go test -race ./...
```

Tests use mock providers and verify the terminal output. See [PLAN.md](PLAN.md#9-implementation-and-verification-notes) for live Rex coverage and remaining manual checks.
