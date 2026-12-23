cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.2.0"
  sha256 "cf648b17fbbcd5cd37497136f504dfd3c823dc1dd2a1b3c62d2a0a6fab812b89"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
