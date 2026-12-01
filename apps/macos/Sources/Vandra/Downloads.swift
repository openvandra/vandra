import AppKit
import WebKit

/// Downloads saves what the page downloads into ~/Downloads, never over a
/// file there, and copies a file the page asks for onto the clipboard.
final class Downloads: NSObject, WKDownloadDelegate {
    /// The largest file copied onto the clipboard.
    static let copyLimit: Int64 = 512 << 20
    /// At most this many at once; more are refused.
    private static let maxActive = 32

    var log: ((String) -> Void)?

    private enum Purpose {
        case save(name: String? = nil, reply: ((Any?, String?) -> Void)? = nil)
        case copy(name: String, reply: (Any?, String?) -> Void)
    }

    private struct Job {
        let purpose: Purpose
        var destination: URL?
    }

    private var jobs: [WKDownload: Job] = [:]
    private var starting = 0

    /// Copies are kept here, under the app's caches, till the next copy.
    private let copies = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
        .appendingPathComponent(Bundle.main.bundleIdentifier ?? "dev.vandra.app")
        .appendingPathComponent("Copies")

    /// save takes a download the page started, into ~/Downloads.
    func save(_ download: WKDownload) {
        guard jobs.count + starting < Self.maxActive else {
            log?("download refused: too many at once")
            return download.cancel()
        }
        download.delegate = self
        jobs[download] = Job(purpose: .save())
    }

    /// A blob is handed over explicitly after the page has read the Node,
    /// when the click's user activation may already have expired.
    func save(_ url: URL, name: String, in web: WKWebView, reply: @escaping (Any?, String?) -> Void) {
        guard jobs.count + starting < Self.maxActive else { return reply(nil, "too many at once") }
        starting += 1
        web.startDownload(using: URLRequest(url: url)) { [weak self] download in
            guard let self else { return download.cancel() }
            starting -= 1
            download.delegate = self
            jobs[download] = Job(purpose: .save(name: name, reply: reply))
        }
    }

    /// copy reads url in web, then puts it on the clipboard as a file
    /// called name, replacing the copy before it.
    func copy(_ url: URL, name: String, in web: WKWebView, reply: @escaping (Any?, String?) -> Void) {
        guard jobs.count + starting < Self.maxActive else { return reply(nil, "too many at once") }
        try? FileManager.default.removeItem(at: copies)
        starting += 1
        web.startDownload(using: URLRequest(url: url)) { [weak self] download in
            guard let self else { return download.cancel() }
            starting -= 1
            download.delegate = self
            jobs[download] = Job(purpose: .copy(name: name, reply: reply))
        }
    }

    func download(
        _ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String,
        completionHandler: @escaping (URL?) -> Void
    ) {
        guard let job = jobs[download] else { return completionHandler(nil) }
        let fm = FileManager.default
        let destination: URL
        switch job.purpose {
        case .save(let name, _):
            let folder = fm.urls(for: .downloadsDirectory, in: .userDomainMask)[0]
            let taken = Set(jobs.values.compactMap { $0.destination?.lastPathComponent })
            destination = uniqueFile(in: folder, named: safeFileName(name ?? suggestedFilename)) {
                taken.contains($0) || fm.fileExists(atPath: folder.appendingPathComponent($0).path)
            }
        case .copy(let name, let reply):
            let size = response.expectedContentLength
            guard size >= 0, size <= Self.copyLimit else {
                jobs[download] = nil
                reply(nil, "too large to copy")
                return completionHandler(nil)
            }
            let folder = copies.appendingPathComponent(UUID().uuidString)
            do {
                try fm.createDirectory(at: folder, withIntermediateDirectories: true)
            } catch {
                jobs[download] = nil
                log?("copy failed: \(error.localizedDescription)")
                reply(nil, "copy failed")
                return completionHandler(nil)
            }
            destination = folder.appendingPathComponent(safeFileName(name))
        }
        jobs[download]?.destination = destination
        completionHandler(destination)
    }

    func downloadDidFinish(_ download: WKDownload) {
        guard let job = jobs.removeValue(forKey: download), let file = job.destination else { return }
        switch job.purpose {
        case .save(_, let reply):
            NSWorkspace.shared.activateFileViewerSelecting([file])
            reply?(nil, nil)
            DistributedNotificationCenter.default().post(
                name: Notification.Name("com.apple.DownloadFileFinished"), object: file.path)
        case .copy(_, let reply):
            let board = NSPasteboard.general
            board.clearContents()
            if board.writeObjects([file as NSURL]) {
                reply(nil, nil)
            } else {
                log?("copy failed: the clipboard refused the file")
                reply(nil, "copy failed")
            }
        }
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        guard let job = jobs.removeValue(forKey: download) else { return }
        log?("download failed: \(error.localizedDescription)")
        switch job.purpose {
        case .save(_, let reply): reply?(nil, "download failed")
        case .copy(_, let reply): reply(nil, "copy failed")
        }
    }
}
