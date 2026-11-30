cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.3.1"
  sha256 "f27296bcf48cefea5a94d118157db4bebe6dde957887143218debf228641ec06"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
