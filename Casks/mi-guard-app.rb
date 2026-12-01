cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.7.1"
  sha256 "4347b6f700dce4a2fafb9a80c1552ad722097e7ada0da79ff60045d5e9a70feb"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
