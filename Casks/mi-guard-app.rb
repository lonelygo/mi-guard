cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.2.1"
  sha256 "78c5586c40042884ca9df7e591d3317bb9af23af9dba785fdbc7e6de9bdcec1e"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
