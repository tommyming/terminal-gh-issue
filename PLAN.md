# Project: Rex-Native Dual-Mode Read-Only GitHub Issue TUI (v1)

## 0. Decisions

Open questions from the first draft, answered on 2026-11-29. Each decision is applied in the sections below.

| # | Question | Decision |
| - | -------- | -------- |
| 1 | Tech stack | **Go + Bubble Tea v2** (with Bubbles, Lip Gloss and Glamour v2). One static binary. |
| 2 | Highlight-to-copy | **No in-app drag selection in v1.** Copying uses Rex's own selection and Copy Mode; `m` toggles mouse capture. OSC 52 is used only for app-initiated copies (`y` = copy issue URL). |
| 3 | OSC 7501 lifecycle | **Follow the spec (rev 0.4).** Never `clear` on exit; `idle` only when quitting mid-work; `blocked:kind=auth` for missing credentials; no startup probe. |
| 4 | Mode 2 output format | **Streamed Markdown** with three fixed headings. No JSON. |
| 5 | Keyboard links | **`n` / `p`** move a highlight between links; `o` / `Enter` opens the highlighted one. |
| 6 | v1 scope extras | **In:** `/pull/N` URLs, `gh auth token` fallback, OSC 7577 resume, timeline events. **Out:** GitHub Enterprise hosts. |
| 7 | Verifying Mode 2 | **Mock servers only.** Real LLM providers are verified by the user. |
| 8 | Live Rex testing | **Allowed.** The implementer may open and close its own test tabs, send keys and capture the screen, and never touches the user's pane. |
| 9 | Naming | Binary **`gh-triage`**; config `~/.config/gh-triage/config.toml`; keep `--mode=ai\|raw` (`raw` = Mode 1). |

## 1. Goal

Build a strictly read-only, Rex-native Terminal User Interface (TUI) that accepts a public GitHub issue URL, fetches the issue and its comments, and lets the user switch between two modes:

1. **Mode 1 — Issue View (No-AI):** Displays the rendered GitHub issue and comment thread directly. Works without any LLM API key or local model server.
2. **Mode 2 — AI Triage View:** Runs an LLM triage analysis on the cached issue data and renders a structured report.

The app must never modify local files or write to GitHub, and it should integrate natively with **Superlogical Rex** via standard terminal protocols (OSC 7501, OSC 7577, OSC 52, OSC 8) so it works seamlessly across local and remote persistent sessions.

## 2. Tech Stack

*Decided: Go + Bubble Tea v2 (decision 1). It is the only candidate where every protocol this app relies on is first-party, and it builds one static binary that can be dropped onto a remote Rex server.*

* **Language / TUI Framework:** Go + [`charm.land/bubbletea/v2`](https://pkg.go.dev/charm.land/bubbletea/v2) v2.1.2+ — first-party OSC 7501 (`View.ProgramStatus`, shipped in v2.1.0), OSC 7577 (`View.ProgramResume`), OSC 52 (`tea.SetClipboard`), mouse click/release/motion messages, and alt screen / mouse mode as declarative `View` fields.
* **Components / styling:** `charm.land/bubbles/v2` (`textinput`, `viewport`, `spinner`), `charm.land/lipgloss/v2`.
* **Markdown Renderer:** Glamour v2 (`charm.land/glamour/v2`): GFM (tables, task lists, strikethrough, bare-URL autolink) with native OSC 8 hyperlinks (`WithHyperlinkMode(ansi.HyperlinkModeInline)`: link text underlined, URL hidden, as on github.com).
* **HTTP Client:** Go standard library `net/http` for the GitHub REST API and for SSE streaming from LLM providers.
* **Config:** TOML (`BurntSushi/toml`).
* **Clipboard:** **OSC 52** via `tea.SetClipboard` (works on remote Rex servers over SSH/Tailscale). Used only for app-initiated copies; see decision 2.
* **Browser Launch:** `os/exec` → `open` (macOS) / `xdg-open` (Linux, FreeBSD) / `start` (Windows), detached from the terminal.
* **Distribution:** single static binary (`CGO_ENABLED=0`), cross-compiled for linux (amd64/arm64), darwin (amd64/arm64) and freebsd (amd64). `gh-triage` must be on the `PATH` of the Rex host for `rex run` and for OSC 7577 resume.

## 3. Architecture

```text
[ CLI Args (`rex run`) / URL Input Box ]
       │
       ▼
[ GitHub Fetcher ] ──(GET issue + comments + timeline, read-only)──▶ GitHub REST API
       │
       ▼
[ In-Memory Issue Cache ]
       │
       ├─▶ [ Mode 1: Issue View (No-AI) ] ────────────────────────────────────▶ [ Markdown Renderer ]
       │                                                                        ▲
       └─▶ [ Mode 2: AI Triage View ] ──(Lazy / On-Demand)──▶ [ LLM Provider ] ─┘
                                                                                          │
                                                                                          ▼
                                                                                  [ Main Viewport ]
                                                                                          │
       ┌──────────────────────────────────────────────────────────────────────────────────┘
       │  viewport frames and the sequences below are all written to the same PTY
       │
       ├── OSC 7501  program status (idle / working / blocked / done / error)
       ├── OSC 7577  program resume (relaunch with the same URL after a Rex restart)
       ├── OSC 8     clickable issue, PR and reference links
       └── OSC 52    app-initiated copy (`y` = issue URL)
                                         │
                                         ▼
              [ PTY ] ──▶ [ Rex Server ] ──▶ [ Rex Client (Mac/iOS) ]
```

## 4. Technical Constraints to Handle Upfront

1. **Fetch Once, Run AI Lazily:** Cache the fetched GitHub issue in memory. Switching between Mode 1 and Mode 2 must never re-fetch from GitHub. Trigger the LLM only when the user enters Mode 2 for the first time on that URL; `r` (Mode 2 only) re-runs it and replaces the cached triage. `--mode=ai` applies to the URL given on the command line; a URL typed into the input box afterwards always opens in Mode 1.
2. **Copying Uses Rex's Native Selection (revised):** The first draft assumed Rex had no copy mode and planned in-app drag-to-select. Rex `0.1.0-preview.35` (the installed build) already has native text selection, a copy-on-select setting and a keyboard Copy Mode (`⇧⌘C`, vim-style `v`/`y`), so v1 does **not** implement in-app selection. Mouse capture stays on by default for wheel scrolling and link clicks; `m` toggles it off so Rex's own selection can be used. OSC 52 is kept only for app-initiated copies (`y` = copy the issue URL). Revisit in-app selection after v1 if native selection proves awkward while the mouse is captured.
3. **Rex Beta Stability:** Rex is in beta and its CLI/Server APIs may change. Do not hard-code fragile `rex` CLI orchestration into v1. Anchor Rex-native behavior on terminal protocols that travel over the PTY, work remotely over SSH/Tailscale, and degrade safely in other terminals: **OSC 7501 Program Status** (rev 0.4) and **OSC 7577 Program Resume** (rev 0.5), both specified in the Rex docs, plus OSC 8 and OSC 52.
4. **BYO Subscription vs. API:** Consumer subscriptions (e.g., Claude Pro, ChatGPT Plus) do not expose an official API for third-party TUIs. Support **OpenAI-compatible API endpoints** (covering OpenAI, Gemini, OpenRouter, and localhost Ollama at `http://localhost:11434/v1` with one client) plus Anthropic's Messages API. *(Optional future extension: shell out to local subscription CLIs like `claude -p` or `gemini`.)*
5. **Public GitHub Rate Limits:** Unauthenticated GitHub REST API requests cap at **60 requests/hour per IP**, and one issue costs at least 3 requests. Token resolution order: `GITHUB_TOKEN` → `gh auth token` (when the `gh` CLI is installed and logged in) → unauthenticated. The token lives in memory only and is sent only to `api.github.com`.
6. **Issue Content Is Untrusted Input:** Titles, bodies, comments and labels come from third parties, and so does everything the LLM writes about them. Strip `ESC` and C0/C1 control characters (keep `\n`, `\t`) from all of it before rendering, so a crafted issue cannot emit escape sequences through this app. Wrap only `http(s)` URLs in OSC 8.

## 5. Core Requirements

### A. Layout & Mode Switching

1. **Top Input Bar (Fixed Height: 3 lines)**
   * Single-line text input accepting a public GitHub issue or pull request URL (e.g., `https://github.com/owner/repo/issues/123`).
   * Validate URL format on `Enter`. Show inline validation errors if malformed.
   * Support bracketed paste and `Ctrl+U` to clear.
   * The input is focused at startup only when no URL was passed on the command line; otherwise the viewport has focus. A successful submit moves focus to the viewport.
2. **Mode Tab Bar (Fixed Height: 1 line)**
   * Displays `[1] Issue (No-AI)` and `[2] AI Triage` with clear active-mode highlighting.
   * Switch modes via `1` / `2` or `t` when the input box is not focused.
   * Default to **Mode 1 (No-AI)** on startup and after fetching a new issue, unless the app was started with `--mode=ai` (`raw` = Mode 1, `ai` = Mode 2). With `--mode=ai`, the triage starts as soon as the command-line URL has been fetched.
3. **Main Viewport (Remaining Terminal Height)**
   * Renders the active mode's content with independent scroll positions per mode.
   * **Mode 1 (Issue View — No-AI):**
     * Header block: Issue title, `#number`, state (`Open`/`Closed`, plus `Merged` for pull requests), author, timestamps, and labels.
     * Body: Rendered Markdown of the issue description.
     * Comments and timeline: Chronological list of comments with author, timestamp, and rendered Markdown body, with timeline events interleaved by timestamp as one-line entries (cross-referenced, referenced, closed, reopened, labeled, unlabeled, merged, connected).
     * All `http(s)` URLs in the body/comments are clickable (OSC 8) and openable in the system browser by mouse or keyboard.
   * **Mode 2 (AI Triage View):**
     * **Lazy Execution:** Do not call the LLM until the user switches to Mode 2 for the first time on that URL. `r` re-runs the triage (Mode 2 only). Cache the result per issue URL.
     * If no LLM provider is configured or its credentials are missing, show a clear inline setup hint (the exact config to add) instead of crashing, and report `blocked:kind=auth` over OSC 7501.
     * **Streamed Markdown (decision 4):** the model's output is rendered live through the same Markdown renderer as Mode 1, in exactly three `##` sections:
       1. **Summary:** a fixed bullet list — **Problem** (concise problem statement), **Reproduction** (`steps-provided` / `partial` / `none`, judged from the report), **Severity** (`critical` / `major` / `minor` / `trivial`), **Category** (`bug` / `feature-request` / `question` / `docs` / `performance` / `regression`) — followed by a short paragraph.
       2. **Supporting Messages & References:** key quotes with their authors, comment permalinks, and related URLs (OSC 8 clickable + keyboard `o`/`Enter` to open in browser).
       3. **Possible Step-by-Step Task List:** numbered, actionable investigation or fix steps (read-only display).
     * No JSON is requested or parsed. If the model omits or renames a heading, its text is shown as is; that is not an error.
4. **Status / Footer Bar (Fixed Height: 1 line)**
   * Displays active mode, provider/model (when in Mode 2), loading spinner, scroll percentage, the highlighted link's URL, transient toasts (`Copied!`), and keybinding hints (`1/2` mode, `Tab` focus, `j/k` scroll, `n/p` link, `o` open link, `y` copy URL, `m` mouse toggle, `q` quit).
   * On narrow (mobile) terminals the hints truncate first; mode, status and scroll percentage stay visible.

### B. Smooth Scroll, Copy & Mouse (Both Modes)

* **Smooth Scroll:** 1-line-per-tick interpolated scrolling (60 FPS tick rate) for mouse wheel and keyboard (`j`/`k`, `Up`/`Down`, `PageUp`/`PageDown`/`Space`, `Home`/`End`). One wheel tick scrolls 3 lines. Each mode keeps its own scroll position across mode switches and resizes.
* **Keys:**

  | Key | Action |
  | -- | ------ |
  | `1` / `2` / `t` | Switch mode / toggle mode (viewport focused) |
  | `Tab` / `Shift+Tab` | Toggle focus between the input box and the viewport |
  | `Esc` | Blur the input box; clear the highlighted link |
  | `j`/`↓`, `k`/`↑` | Scroll down/up one line, as in vim and less |
  | `PgUp`/`PgDn`/`Space`, `g`/`Home`, `G`/`End` | Page up/down or jump to top/bottom |
  | `n` / `p` | Next / previous link in the viewport (wraps around); the footer shows its URL |
  | `o` / `Enter` | Open the highlighted link in the system browser |
  | `Ctrl+U` in input | Clear the URL field |
  | `y` | Copy the issue/PR URL via **OSC 52**; show `Copied!` |
  | `m` | Toggle mouse capture |
  | `r` | Re-run the AI triage (Mode 2 only) |
  | `q` / `Ctrl+C` | Quit (`Ctrl+C` also works while typing) |

* **Copy (decision 2):** copying is left to Rex's native selection and Copy Mode. The app's only clipboard write is `y`.
* **Mouse:** capture is **on** by default (cell-motion mode). The wheel scrolls, and a click on a link opens it — the app hit-tests the click against link cells, because a captured click never reaches the terminal's own link handler. `m` turns capture **off** so Rex's native drag selection works; while it is off the wheel goes to Rex (scrolling is keyboard-only) and links are opened by the terminal's own OSC 8 handling. The footer shows `mouse:on` / `mouse:off`.

### C. GitHub Data Fetching (Read-Only)

* Parse `owner`, `repo`, and `number` from the pasted URL. Accept `…/issues/N` and `…/pull/N`, with or without scheme, with an optional trailing slash, query or fragment. `github.com` only in v1; other hosts get a clear validation error.
* Token: `GITHUB_TOKEN` → `gh auth token` (short timeout; any failure is ignored) → unauthenticated.
* Fetch via GitHub REST API (`Accept: application/vnd.github+json`, `X-GitHub-Api-Version: 2022-11-28`, `per_page=100`, follow `Link: rel="next"`):
  * `GET /repos/{owner}/{repo}/issues/{number}` — a pull request comes back through the same endpoint and carries a `pull_request` key with `merged_at`.
  * `GET /repos/{owner}/{repo}/issues/{number}/comments` — issue and PR conversation comments (review comments excluded).
  * `GET /repos/{owner}/{repo}/issues/{number}/timeline` — timeline events; skip `commented` events, which duplicate the comments.
* Sanitize every text field (constraint 6) before it reaches the cache.
* Handle HTTP 403/429 rate-limit errors gracefully by displaying the `x-ratelimit-reset` time and the `GITHUB_TOKEN` hint, and report `blocked:kind=auth` (see E.1).
* Cache per canonical URL in memory; re-entering the same URL reuses the cache.

### D. LLM Provider Layer (Mode 2 Only)

* Load configuration from `~/.config/gh-triage/config.toml` (with env var overrides). The app never creates or edits this file.
* **Graceful Degradation:** Missing LLM config must not block app startup or Mode 1 usage.
* Support two provider modes, both streamed over SSE:
  1. **OpenAI-Compatible API (Default):** Configurable `base_url`, `api_key`, and `model` (`POST {base_url}/chat/completions`, `stream: true`).
     * Works out of the box with **Ollama** (`base_url = "http://localhost:11434/v1"`, `api_key = "ollama"`).
     * Works with OpenAI, OpenRouter, and Gemini's OpenAI-compatible endpoint.
  2. **Anthropic API:** Native Messages API support via `ANTHROPIC_API_KEY` (`POST https://api.anthropic.com/v1/messages`, `stream: true`).
* **Model input:** issue title, state, labels and body, every comment (author, time, body) and the compact timeline. Above ~60k characters keep the body plus the first 15 and last 15 comments, insert an `… N comments omitted …` marker, and say so in the Mode 2 header. A timeline with more than 100 events keeps its first and last 50, and the Mode 2 header says so as well.
* **Output contract (decision 4):** Markdown with the three fixed `##` headings from A.3, rendered live while it streams; a spinner shows until the first token arrives. The prompt forbids inventing URLs, and only `http(s)` URLs that occur in the fetched issue data become OSC 8 links in Mode 2; anything else the model emits stays plain text.
* **Testing (decision 7):** all provider logic is exercised against `httptest` mock servers (SSE chunks, 401, 429, 5xx, truncated stream, missing headings). Real providers are verified by the user.

Config file and environment overrides:

```toml
[llm]
provider = "openai"                      # "openai" (any OpenAI-compatible endpoint) or "anthropic"
base_url = "http://localhost:11434/v1"   # openai provider only
model    = "llama3.2"                    # required
api_key  = "ollama"                      # optional for localhost endpoints
```

| Config key | Environment override (in order) |
| ---------- | ------------------------------- |
| `provider` | `LLM_PROVIDER` |
| `base_url` | `LLM_BASE_URL` |
| `model`    | `LLM_MODEL` |
| `api_key`  | `LLM_API_KEY`, then `OPENAI_API_KEY` or `ANTHROPIC_API_KEY` for the selected provider |

### E. Rex-Native Integration (Superlogical Rex / `libghostty`)

1. **Program Status Protocol (OSC 7501, rev 0.4):**
   * Reports go through Bubble Tea: set `View.ProgramStatus` (state, `app="gh-triage"`, `kind`, `progress`, `message`). Bubble Tea sends a report whenever it changes and repeats `app` on every report, as the spec requires. `msg` is a single plain-text line of at most 2048 bytes.
   * No startup probe (decision 3): the spec makes detection optional and nothing in the app would change based on the answer. Compliant terminals ignore unknown OSCs, so reports are safe everywhere.
   * Lifecycle (decision 3):

     | Situation | Report |
     | --------- | ------ |
     | Started, waiting for a URL | `idle` — "Paste a GitHub issue URL" |
     | Issue loaded and being read (Mode 1) | `idle` — "Viewing owner/repo#123" |
     | Fetching from GitHub | `working` — "Fetching owner/repo#123" (`progress` = completed request groups: issue, comments, timeline) |
     | GitHub rate limit hit (403/429) | `blocked:kind=auth` — "GitHub rate limit resets 14:02Z; set GITHUB_TOKEN" |
     | Mode 2 entered with no usable LLM config, or the provider rejects the key (401/403) | `blocked:kind=auth` — one-line hint naming the missing key or config file |
     | Running the triage | `working` — "Analyzing with <model>" (no `progress`: a token count is not a percentage) |
     | Triage finished | `done` — "Triage ready for owner/repo#123" |
     | Network error, GitHub 404/5xx, malformed LLM stream | `error` — short error summary |
     | Quitting while a fetch or triage is running | `idle`, then exit (interrupted work reports `idle`) |
     | Quitting otherwise | Nothing. `done`/`error` stay so Rex's session picker and tab header keep showing them; the terminal drops `idle`/`blocked` records itself on exit. `clear` is never sent on exit. |

   * Before Phase 4, check Bubble Tea's release notes for the fix to stale reports after quit or suspend (upstream issue #1845).
2. **Rex Block & CLI Entry Point:**
   * Accept an optional positional CLI argument (`<github-issue-url>`) and optional `--mode=ai|raw` flag so users or coding agents can spawn the app directly inside a new Rex block (e.g., `rex run -- gh-triage https://github.com/owner/repo/issues/123`). `rex run -- COMMAND…` opens a new tab, which closes again when the app exits unless `--keep-open` is passed.
3. **Program Resume Protocol (OSC 7577, rev 0.5):**
   * While an issue is loaded, set `View.ProgramResume` to `Args: [gh-triage, --mode=<raw|ai>, <url>]`, `Dir: <cwd>`, re-reporting whenever the URL or mode flag changes. After a Rex server restart the viewer then comes back on the same issue (it re-fetches; nothing is stored on disk).
   * Bubble Tea builds the report (`pid`, `time`, `argv`, `mac` from `OSC7577_TOKEN`) and sends nothing when the terminal did not supply the token. Confirm its quit behavior (nil clears the record) in Phase 1.
   * On a normal quit, clear the record. Do not clear on `SIGHUP`/`SIGTERM`/loss of the terminal: that is exactly when the record is needed.
   * The app reports, so it must remove `OSC7577_TOKEN` from the environment of every child it starts (browser opener, `gh`).
4. **`libghostty` & Remote Rex Server Compatibility:**
   * Use **OSC 52** for app-initiated copies (decision 2) so `y` works when running on a remote Linux/FreeBSD Rex server accessed from a macOS/iOS Rex client.
   * Use **OSC 8** for all clickable issue and reference links.
   * Set the window title (`View.WindowTitle`) to `owner/repo#123 · gh-triage` so Rex tab headers identify the issue.
   * Handle rapid `SIGWINCH` resize events cleanly so persistent sessions reattach without layout corruption across desktop and mobile clients: re-render Markdown at the new width, keep each mode's scroll position, and show a "terminal too small" message instead of a broken layout below the minimum size.
   * If inline images from GitHub issues are added in a later version, target the **Kitty graphics protocol** (supported by Rex/`libghostty`; do not use Sixel or iTerm2 image sequences).

### F. Verification

* **Unit tests (Go `testing`):** URL parsing (issue/PR, scheme-less, trailing path/query/fragment, other hosts, malformed), token resolution order (with a fake `gh` on `PATH`), pagination, rate-limit handling, sanitization, OSC 7501 state mapping, OSC 8 link policy.
* **Provider tests:** `httptest` mock OpenAI-compatible and Anthropic servers.
* **TUI tests:** Drive the Bubble Tea model directly for controls, loading, and caching. Run the real renderer for OSC output and use a test-only `vt10x` terminal to assert the resulting screen.
* **Live Rex (allowed, decision 8):** run the binary in a new tab (`rex run -- gh-triage <url>`), drive it with `rex send-key`, read it with `rex capture`. Check tab-header status indicators, link clicks, `m` plus native selection / Copy Mode, and resize. Open and close only the implementer's own tabs; never send input to the user's pane.
* **Not verified by the implementer:** real LLM providers (decision 7).

## 6. Implementation Milestones

Complete and verify each phase before moving to the next:

* **Phase 1: Skeleton, CLI Args, Config & Mode Tabs**
  * Initialize project, CLI argument parser (`<url>`, `--mode=ai|raw`), config loader (allowing empty LLM config), and 4-part TUI layout (Input, Mode Tabs, Viewport, Footer) with clean terminal restoration and `SIGWINCH` resize handling.
  * OSC 7501 `idle`, the OSC 7577 resume record and the window title wired through `View`.
* **Phase 2: GitHub Fetcher & Mode 1 (No-AI Issue View)**
  * Implement URL parser (issues and PRs), token resolution, paginated REST client (issue, comments, timeline), sanitizer, in-memory issue cache, and Markdown rendering for the issue body and comments. OSC 7501 fetch lifecycle (`working` / `blocked:kind=auth` / `error` / `idle`).
  * Add unit tests for URL parsing, token precedence, pagination, rate-limit handling and sanitization.
* **Phase 3: LLM Provider & Mode 2 (AI Triage View)**
  * Implement OpenAI-compatible (Ollama-ready) and Anthropic SSE clients, the prompt with the three fixed headings, live Markdown rendering, lazy execution on Mode 2 entry and per-URL caching. OSC 7501 triage lifecycle (`working` / `blocked:kind=auth` / `done` / `error`).
  * Test against `httptest` mock servers.
* **Phase 4: Viewport Polish & Rex-Native Protocols**
  * Add 60 FPS smooth scroll interpolation (with independent scroll state per mode), keyboard link cycling (`n`/`p`/`o`) and click hit-testing (Bubble Tea's `View.OnMouse`, or link ranges recorded while wrapping content — whichever works) with the external browser opener, the `m` mouse capture toggle, `y` OSC 52 copy, and the exit semantics for OSC 7501/7577.
  * Run the live Rex verification pass (F).

## 7. Explicitly Out of Scope for v1

* In-app mouse drag selection (decision 2) and GitHub Enterprise hosts (decision 6).
* Any write to GitHub or to local files: no comments, reactions or labels, and no cache, state or config files.
* PR review comments and review threads, inline images, `#123` / `@mention` autolinking, and jumping to a `#issuecomment-…` anchor.
* Shelling out to subscription CLIs (`claude -p`, `gemini`): possible later extension.

## 8. Clarifications Made During Review

Details the first draft left open, resolved with the simplest behavior consistent with the decisions above. Change any of them before or during implementation.

* `--mode=ai` applies to the command-line URL only; URLs typed later open in Mode 1 (constraint 1).
* `r` re-runs only from Mode 2, so a stray keypress in Mode 1 never spends tokens.
* Startup focus, `Esc` and `g`/`G` behavior (A.1 and the key table in B).
* OSC 8 is emitted for `http(s)` URLs only; other schemes render as plain text (constraint 6).
* In Mode 2, only URLs present in the fetched issue data are clickable (D).
* LLM input is capped at ~60k characters (D).
* Window title, minimum layout size and resize behavior (E.4).
* Severity, category and reproduction vocabularies for the triage (A.3).

## 9. Implementation and Verification Notes

* Go 1.26.3, Bubble Tea v2.2.0, and Glamour v2 pinned to `796d313ae2fa` for inline OSC 8 link rendering. Bubbles supplies text input and the spinner; the in-package viewport tracks link cell ranges for scrolling, selection, and click hit-testing.
* Triage uses mock OpenAI-compatible and Anthropic SSE endpoints in tests. The 60,000-character prompt cap keeps at most the first and last 15 comments, reduces that window when necessary, and can trim an exceptionally large body or timeline. `r` reloads provider configuration from disk without writing it.
* Live Rex checks covered fetching and viewing a real GitHub pull request, the missing-provider hint, link selection, smooth scrolling from 0% to 100%, the mouse-capture toggle, pane resize by splitting, parsed OSC 7501 status events, and OSC 7577 registration and normal-quit clearing.
* Restart/relaunch was verified on a separate Rex server with its own Unix socket, state directory, and exact opt-in trust rule. The same block rendered PR `charmbracelet/bubbletea#1845` after restart, with the same trusted resume command and a new viewer process. The main Rex server instance and its config were unchanged. The installed Rex build rejected the newer `rex.match.name` matcher, so the README documents the exact rule that worked.
* A synthetic mouse click in the live Rex tab opened the expected link through a test browser opener; the capture also contained the expected OSC 8 sequence. Automated tests cover click hit-testing and verify OSC 8, OSC 52, OSC 7501 and OSC 7577 emission.
* `CGO_ENABLED=0` builds succeeded for macOS (arm64/amd64), Linux (arm64/amd64), FreeBSD (amd64), and Windows (amd64).
* OSC 52 clipboard delivery was verified in a dedicated live Rex tab: after pressing `y`, Rex's `clipboard_read` returned the exact 52-byte PR URL, and the macOS pasteboard changed to that same URL.
* Native Rex client paste and keyboard selection were verified using Rex's client actions. `pane.paste` put the copied PR URL into the cleared TUI input. With `mouse:off`, Rex Copy Mode selected the title line and copied the exact PR title to the Mac clipboard.
* The Rex macOS client displayed a blue activity badge on the unfocused `gh-triage-gui-check` tab while the viewer reported `blocked:auth`. The badge disappeared when the same viewer returned to `idle`, confirmed by screenshots with the observer tab selected.
* Real provider checks are left to the user by decision 7.
* On 2026-12-22 `j` was changed to scroll down and `k` to scroll up, as in vim and less. `TestDocumentedKeys` in `internal/app/keys_test.go` sends every key in the README and PLAN tables to the model. It fails when a table lists an untested key, omits a tested one, or pairs `j` or `k` with the wrong arrow. It does not read the Action column.
* On 2026-12-22 the Mode 2 header began to report a trimmed timeline, for example "Prompt trimmed: based on 100 of 131 timeline events (middle events omitted)", and the cached triage keeps that line. When no comment fits, the prompt halves the timeline window until the message fits, so the count stays exact and the last-resort cut cannot split the timeline. `localhost.` now counts as a loopback host for the `OPENAI_API_KEY` rule, and so do names under `.localhost` and spellings that `net.ParseIP` rejects but system resolvers accept, such as `127.1`, `0x7f000001`, and `2130706433`.
