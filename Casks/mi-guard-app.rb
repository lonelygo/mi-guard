cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.3.0"
  sha256 "c953f510d2a0c1bc11698d9042b1e4312157dfd983bb47c91a9260eb6b2f731b"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
