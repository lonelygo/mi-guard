cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.3.0"
  sha256 "ca05dd78ed75e888ac8a841772ada4b7474ab345317215a070c319a588a65179"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
