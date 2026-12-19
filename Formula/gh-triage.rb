class GhTriage < Formula
  desc "Read-only terminal viewer for GitHub issues and pull requests"
  homepage "https://github.com/tommyming/terminal-gh-issue"
  license "MIT"

  head do
    url "https://github.com/tommyming/terminal-gh-issue.git", branch: "main"
    depends_on "go" => :build
  end

  on_macos do
    on_arm do
      url "https://github.com/tommyming/terminal-gh-issue/releases/download/v0.1.0/gh-triage-v0.1.0-darwin-arm64.tar.gz"
      sha256 "05c3a7df2bf9cca5f82656ed96252d0e35c3cd0afd3c4636645af6659b215696"
    end

    on_intel do
      url "https://github.com/tommyming/terminal-gh-issue/releases/download/v0.1.0/gh-triage-v0.1.0-darwin-amd64.tar.gz"
      sha256 "ee0bf2c564e6fd4cf39cbb8b54f5370803726ca663a616627291cee41293c0cb"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/tommyming/terminal-gh-issue/releases/download/v0.1.0/gh-triage-v0.1.0-linux-arm64.tar.gz"
      sha256 "f2814c1adced73f2cc2331225910fe25d4912de5b893de12e1c92f1d208dd4cb"
    end

    on_intel do
      url "https://github.com/tommyming/terminal-gh-issue/releases/download/v0.1.0/gh-triage-v0.1.0-linux-amd64.tar.gz"
      sha256 "4600e4d2a85ba09ed53c4d995ddd8b67fadc8b8325d61d081096209a7914ffc3"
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
