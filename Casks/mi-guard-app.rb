cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.7.5"
  sha256 "2337ed1e2a1e56b20238e083484e69dae8b0faadd837f21307556592014b5e83"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
