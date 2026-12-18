cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.7.6"
  sha256 "04953d929db06fecca42069847e6f4e194eddc8fb69a93cdae144f2afb13c462"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
