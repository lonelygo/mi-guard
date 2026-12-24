cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.4.0"
  sha256 "cac4f4cf3f7c6680c41d5d54d964de740a6878c9aa67fa5903bbfe0de5338558"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
