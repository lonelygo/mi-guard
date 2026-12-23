cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.1.0"
  sha256 "2ab2d3bdd18bc5a2f5b85d3ce62ed4034dafbd6b30e595c0339b601c32d15174"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
