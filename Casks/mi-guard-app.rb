cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.0.1"
  sha256 "6fba4b64687b44557ce70ded57193cf19f8532042e0e4bcc2aa7cb4f9728850d"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
