cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.7.0"
  sha256 "6706f49109e05cd50fc4bb4e37ac7cb6d450d20729d8295f3a8aef3b9fee015c"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
