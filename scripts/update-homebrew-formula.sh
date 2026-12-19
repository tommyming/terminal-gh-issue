#!/bin/sh
set -eu

# Updates Formula/gh-triage.rb from a release tag and SHA256SUMS file.
# Usage:
#   ./scripts/update-homebrew-formula.sh v0.2.0 [path/to/SHA256SUMS]

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo "usage: $0 <tag> [SHA256SUMS]" >&2
  exit 2
fi

tag="$1"
version="${tag#v}"
if [ -z "$version" ] || [ "$version" = "$tag" ]; then
  echo "error: tag must start with 'v' (for example, v0.1.0), got '$tag'" >&2
  exit 2
fi

repo="tommyming/terminal-gh-issue"
base_url="https://github.com/${repo}/releases/download/${tag}"

tmp_sums=""
cleanup() {
  if [ -n "$tmp_sums" ] && [ -f "$tmp_sums" ]; then
    rm -f "$tmp_sums"
  fi
}
trap cleanup EXIT

if [ "$#" -eq 2 ]; then
  sums_file="$2"
else
  tmp_sums="$(mktemp)"
  curl -fsSL "${base_url}/SHA256SUMS" -o "$tmp_sums"
  sums_file="$tmp_sums"
fi

sha_for() {
  asset="gh-triage-${tag}-$1.tar.gz"
  sha="$(awk -v name="$asset" '$2 == name { print $1; exit }' "$sums_file")"
  if [ "${#sha}" -ne 64 ]; then
    echo "error: missing or invalid SHA256 for ${asset} in ${sums_file}" >&2
    exit 1
  fi
  printf '%s' "$sha"
}

darwin_arm64="$(sha_for darwin-arm64)"
darwin_amd64="$(sha_for darwin-amd64)"
linux_arm64="$(sha_for linux-arm64)"
linux_amd64="$(sha_for linux-amd64)"

root_dir="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
formula="${root_dir}/Formula/gh-triage.rb"
tmp_formula="${formula}.tmp.$$"

cat >"$tmp_formula" <<EOF
class GhTriage < Formula
  desc "Read-only terminal viewer for GitHub issues and pull requests"
  homepage "https://github.com/${repo}"
  license "MIT"

  head do
    url "https://github.com/${repo}.git", branch: "main"
    depends_on "go" => :build
  end

  on_macos do
    on_arm do
      url "${base_url}/gh-triage-${tag}-darwin-arm64.tar.gz"
      sha256 "${darwin_arm64}"
    end

    on_intel do
      url "${base_url}/gh-triage-${tag}-darwin-amd64.tar.gz"
      sha256 "${darwin_amd64}"
    end
  end

  on_linux do
    on_arm do
      url "${base_url}/gh-triage-${tag}-linux-arm64.tar.gz"
      sha256 "${linux_arm64}"
    end

    on_intel do
      url "${base_url}/gh-triage-${tag}-linux-amd64.tar.gz"
      sha256 "${linux_amd64}"
    end
  end

  def install
    if build.head?
      system "go", "build", *std_go_args(ldflags: "-s -w"), "./cmd/gh-triage"
    else
      bin.install "gh-triage"
    end
  end

  test do
    assert_match "usage: gh-triage", shell_output("#{bin}/gh-triage --help 2>&1")
  end
end
EOF

mv "$tmp_formula" "$formula"
echo "Updated ${formula} for ${tag}"
