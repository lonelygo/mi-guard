cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.4.0"
  sha256 "2990ecd3ec413642b3a7b110c212d0156eca39850b2773cd3f7aab789c0f0916"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
