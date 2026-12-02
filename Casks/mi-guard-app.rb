cask "mi-guard-app" do
  # BEGIN HOMEBREW_STABLE_METADATA
  version "0.7.2"
  sha256 "735e013d1213c6860ceec930849d0a7ba87f9c8a6891b88ddc1ef33e21220d53"
  # END HOMEBREW_STABLE_METADATA

  url "https://github.com/lonelygo/mi-guard/releases/download/v#{version}/mi-guard-app-#{version}-darwin-arm64.zip"
  name "mi-guard"
  desc "View Mihomo routes, bandwidth measurements, and selection history"
  homepage "https://github.com/lonelygo/mi-guard"

  depends_on arch: :arm64
  depends_on macos: :monterey

  app "mi-guard.app"
end
