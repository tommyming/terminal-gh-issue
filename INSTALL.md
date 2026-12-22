# Install gh-triage

`gh-triage` is a read-only terminal viewer for GitHub issues and pull requests. You do not need Rex, a GitHub token, or an AI provider to open a public issue.

This guide follows [Terminal Browser’s installation layout](https://github.com/zenbu-labs/terminal-browser#installation): a quick install, alternatives, and separate upgrade instructions.

## Install with Homebrew

On macOS and Linux (arm64 and amd64), tap this repository and install the prebuilt release binary directly (no Go installation needed):

```sh
brew tap tommyming/terminal-gh-issue https://github.com/tommyming/terminal-gh-issue
brew install tommyming/terminal-gh-issue/gh-triage
```

To build the latest `main` branch from source instead (requires Go):

```sh
brew install --HEAD tommyming/terminal-gh-issue/gh-triage
```

## Quick install (release archive)

Download an archive for your OS and architecture from [GitHub Releases](https://github.com/tommyming/terminal-gh-issue/releases/latest). Releases include macOS and Linux (arm64 and amd64), FreeBSD (amd64), and Windows (amd64). No Go installation is needed.

1. Verify the download against `SHA256SUMS` from the same release.
2. Extract the archive and place `gh-triage` (`gh-triage.exe` on Windows) in a directory on your `PATH`.
3. Run `gh-triage --help` to check the installation.

If Rex runs on a remote host, install the binary **on that host**, using the host’s OS and architecture.

## Install with Go

Install [Go 1.26.3 or newer](https://go.dev/dl/). Then run:

```sh
go install github.com/tommyming/terminal-gh-issue/cmd/gh-triage@latest
```

Replace `@latest` with a release tag such as `@v0.3.0` to install that release.

## Install from a source checkout

From the root of a checkout that contains `go.mod` and `cmd/gh-triage`:

```sh
go install ./cmd/gh-triage
```

To try the program without installing it, run `go run ./cmd/gh-triage` from the checkout instead.

## Verify and open an issue

Run `gh-triage --help` to confirm the installed command is available. Then open a public pull request:

```sh
gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
```

You should see the title, description, and conversation in **Issue View**. Press `q` to quit. Run `gh-triage` without a URL to paste one into the input.

In Rex, open the same viewer in a new tab:

```sh
rex run -- gh-triage https://github.com/charmbracelet/bubbletea/pull/1845
```

## Upgrade or uninstall

- **Homebrew:** Run `brew update && brew upgrade tommyming/terminal-gh-issue/gh-triage`. To uninstall, run `brew uninstall gh-triage` (and optionally `brew untap tommyming/terminal-gh-issue`).
- **Release archive:** Download and verify the new archive, then replace the installed binary.
- **Go module install:** Rerun the `go install …@latest` command to get the latest published version. Use `@<tag>` or `@<commit>` when you need a specific version.
- **Source checkout:** Update your checkout and rerun `go install ./cmd/gh-triage`.
- **Uninstall:** Remove the installed `gh-triage` executable (`gh-triage.exe` on Windows) from the directory where you installed it. This does not delete any optional config file you created.

Use `go version -m "$(command -v gh-triage)"` in a POSIX shell to inspect the installed build, including its module version when available.

## Troubleshooting

If your shell cannot find `gh-triage`, add the Go binary directory to `PATH`. For macOS and other POSIX shells:

```sh
bin_dir="$(go env GOBIN)"
if [ -z "$bin_dir" ]; then
  bin_dir="$(go env GOPATH | cut -d: -f1)/bin"
fi
export PATH="$bin_dir:$PATH"
gh-triage --help
```

To keep the change, add it to your shell startup file. On Windows, add the directory from `go env GOBIN`, or `bin` under the first `go env GOPATH` directory, to your user `Path`.

| Problem | What to check |
| --- | --- |
| The command works in your shell but not in Rex | Check `PATH` in the Rex host’s shell, not only on the client machine. You can also pass the binary’s absolute path to `rex run --`. |
| Go reports that the module does not contain the command | The remote branch or selected version does not have `cmd/gh-triage`. Install from a checkout that contains the implementation. |
| GitHub reports a rate limit | Set `GITHUB_TOKEN` or sign in with `gh auth login`. Neither is required for anonymous public access. |
| AI Triage says it is not configured | Issue View still works. Configure a provider only if you want AI Triage. See [Optional AI triage](README.md#optional-ai-triage). |
