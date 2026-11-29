import Foundation

enum WebPath {
    static func resolve(_ target: String, within root: URL) -> URL? {
        guard target.hasPrefix("/"), !target.hasPrefix("//"),
              let path = target.split(separator: "?", maxSplits: 1, omittingEmptySubsequences: false).first.map(String.init)?.removingPercentEncoding,
              !path.contains("\0"), !path.contains("\\"),
              !path.split(separator: "/").contains("..") else { return nil }
        let base = root.resolvingSymlinksInPath().standardizedFileURL
        var file = base
        let relative = path == "/" ? "index.html" : String(path.dropFirst())
        // Resolve each prefix even when the requested leaf does not exist.
        for component in relative.split(separator: "/") {
            file = file.appendingPathComponent(String(component)).resolvingSymlinksInPath().standardizedFileURL
            guard file.path.hasPrefix(base.path + "/") else { return nil }
        }
        return file
    }

    static func file(_ target: String, within root: URL) -> URL? {
        guard let file = resolve(target, within: root) else { return nil }
        var directory: ObjCBool = false
        if FileManager.default.fileExists(atPath: file.path, isDirectory: &directory), !directory.boolValue {
            return file
        }
        guard file.pathExtension.isEmpty else { return nil }
        return resolve("/index.html", within: root)
    }
}
