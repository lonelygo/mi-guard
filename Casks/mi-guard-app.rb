cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "1.5.0"
  sha256 "ed6b0353d6a1c2ee88683598cd2041f483c665b76378bd0e414ebdea435c89a0"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
