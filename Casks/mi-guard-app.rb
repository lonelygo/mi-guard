cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.5.0"
  sha256 "108b909fa65359a77bd39fa74c49d6aa7ee41d9ad559d1e3ce040a57c5b5b9f6"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
