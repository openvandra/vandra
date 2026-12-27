import Foundation

/// LaunchAgentConfig inspects the user's launchd service definition without
/// invoking launchctl so the app can stay connect-only when the background
/// service manages the same data directory.
enum LaunchAgentConfig {
    static let label = "vandra.node"

    static var defaultPlistURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/LaunchAgents/\(label).plist")
    }

    static func managedDirectory(plistURL: URL = defaultPlistURL) -> URL? {
        guard let data = try? Data(contentsOf: plistURL),
              let raw = try? PropertyListSerialization.propertyList(from: data, options: [], format: nil),
              let dict = raw as? [String: Any],
              dict["Label"] as? String == label,
              let args = dict["ProgramArguments"] as? [String]
        else { return nil }
        return extractDirArgument(from: args)
    }

    static func manages(dir: URL, plistURL: URL = defaultPlistURL) -> Bool {
        guard let managed = managedDirectory(plistURL: plistURL) else { return false }
        return canonicalPath(managed) == canonicalPath(dir)
    }

    /// canonicalPath resolves symlinks on the longest existing prefix so path
    /// aliases (such as /tmp and /private/tmp) compare equal even before dir exists.
    static func canonicalPath(_ url: URL) -> String {
        let fm = FileManager.default
        var current = url.standardizedFileURL
        var tail: [String] = []
        while !fm.fileExists(atPath: current.path) {
            let parent = current.deletingLastPathComponent()
            if parent.path == current.path {
                return url.standardizedFileURL.path
            }
            tail.append(current.lastPathComponent)
            current = parent
        }
        var resolved = current.resolvingSymlinksInPath()
        for component in tail.reversed() {
            resolved.appendPathComponent(component)
        }
        return resolved.standardizedFileURL.path
    }

    private static func extractDirArgument(from args: [String]) -> URL? {
        var i = 0
        while i < args.count {
            let arg = args[i]
            if arg == "--dir", i + 1 < args.count {
                let value = args[i + 1]
                return value.isEmpty ? nil : URL(fileURLWithPath: value)
            }
            if arg.hasPrefix("--dir=") {
                let value = String(arg.dropFirst("--dir=".count))
                return value.isEmpty ? nil : URL(fileURLWithPath: value)
            }
            i += 1
        }
        return nil
    }
}

struct NodeHealth: Decodable {
    let running: Bool
    let runner: String?
    let service: String?
}
