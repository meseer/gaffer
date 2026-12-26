class Gaffer < Formula
  desc "Shared agent automation, adversarial PR review, and headless Mac runner CLI"
  homepage "https://github.com/meseer/gaffer"
  url "https://github.com/meseer/gaffer/archive/refs/tags/v1.0.0.tar.gz"
  # Update sha256 when cutting a release (or install via --HEAD / local checkout).
  head "https://github.com/meseer/gaffer.git", branch: "main"
  license "MIT"

  depends_on "gh"
  depends_on "go" => :build

  def install
    ldflags = %W[
      -s -w
      -X main.version=#{version}
    ]
    system "go", "build", *std_go_args(ldflags: ldflags), "./cmd/gaffer"
  end

  test do
    assert_match "gaffer", shell_output("#{bin}/gaffer version")
  end
end
