cask "arbetern" do
  version "0.1.0"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"

  url "https://github.com/justmike1/arbetern/releases/download/desktop-v#{version}/Arbetern-#{version}-universal.dmg"
  name "Arbetern"
  desc "Desktop client for a self-hosted arbetern deployment"
  homepage "https://github.com/justmike1/arbetern"

  livecheck do
    url :url
    regex(/^desktop-v(\d+(?:\.\d+)+)$/i)
    strategy :github_releases do |json, regex|
      json.map do |release|
        next if release["draft"] || release["prerelease"]

        match = release["tag_name"]&.match(regex)
        next if match.blank?

        match[1]
      end
    end
  end

  depends_on macos: :sonoma

  app "Arbetern.app"

  # A release built without an Apple Developer ID is signed ad hoc, which Gatekeeper will not open from a download.
  postflight_steps do
    run "/usr/bin/xattr",
        args:           ["-dr", "com.apple.quarantine", "{{appdir}}/Arbetern.app"],
        writable_paths: ["Arbetern.app"],
        writable_base:  :appdir,
        must_succeed:   false
  end

  uninstall quit: "io.github.justmike1.arbetern"

  zap trash: [
    "~/Library/Application Support/io.github.justmike1.arbetern",
    "~/Library/Caches/io.github.justmike1.arbetern",
    "~/Library/Logs/io.github.justmike1.arbetern",
    "~/Library/Preferences/io.github.justmike1.arbetern.plist",
    "~/Library/Saved Application State/io.github.justmike1.arbetern.savedState",
    "~/Library/WebKit/io.github.justmike1.arbetern",
  ]
end
