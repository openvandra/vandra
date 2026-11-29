import Foundation

/// PageLog keeps what went wrong in the page, which has no log of its own
/// here: its errors, and its web process ending. Like the Node's crash log,
/// it is cut back rather than rotated.
final class PageLog {
    private let url: URL

    init(logs: URL) {
        url = logs.appendingPathComponent("page.log")
    }

    func write(_ text: String) {
        let fm = FileManager.default
        try? fm.createDirectory(at: url.deletingLastPathComponent(), withIntermediateDirectories: true)
        let size = (try? fm.attributesOfItem(atPath: url.path)[.size] as? Int) ?? 0
        if size > 1 << 20 { try? fm.removeItem(at: url) }
        if !fm.fileExists(atPath: url.path) {
            fm.createFile(atPath: url.path, contents: nil, attributes: [.posixPermissions: 0o600])
        }
        guard let h = FileHandle(forWritingAtPath: url.path) else { return }
        defer { try? h.close() }
        h.seekToEndOfFile()
        let line = "\(ISO8601DateFormatter().string(from: Date())) \(text.prefix(4000))\n"
        h.write(Data(line.utf8))
    }
}
