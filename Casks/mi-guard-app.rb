cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.0.0"
  sha256 "11e909ac950087ff3b01042ec1cbebb7644a661cbdfe541d6e64d0fb2ba3d243"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
