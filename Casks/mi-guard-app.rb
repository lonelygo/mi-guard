cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.6.0"
  sha256 "b0cc63086ae71eab203cb004b52413f906dea6babd47e601479384cccd307222"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
