import UIKit
import WebKit

/// ShareDownloads takes what the page downloads into a temporary folder
/// and offers it in the share sheet, where it is saved or sent on.
final class ShareDownloads: NSObject, WKDownloadDelegate {
    /// At most this many at once; more are refused.
    private static let maxActive = 8

    private weak var presenter: UIViewController?
    private var destinations: [WKDownload: URL] = [:]
    /// Each download's own folder is here, kept till the next one starts.
    private let folder = FileManager.default.temporaryDirectory.appendingPathComponent("Downloads")

    init(presenter: UIViewController) {
        self.presenter = presenter
    }

    func take(_ download: WKDownload) {
        guard destinations.count < Self.maxActive else { return download.cancel() }
        download.delegate = self
    }

    func download(
        _ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String,
        completionHandler: @escaping (URL?) -> Void
    ) {
        let fm = FileManager.default
        if destinations.isEmpty { try? fm.removeItem(at: folder) }
        let own = folder.appendingPathComponent(UUID().uuidString)
        guard (try? fm.createDirectory(at: own, withIntermediateDirectories: true)) != nil else {
            return completionHandler(nil)
        }
        let name = (suggestedFilename as NSString).lastPathComponent
        let file = own.appendingPathComponent(name.isEmpty || name == ".." ? "Download" : name)
        destinations[download] = file
        completionHandler(file)
    }

    func downloadDidFinish(_ download: WKDownload) {
        guard let file = destinations.removeValue(forKey: download), let presenter else { return }
        let share = UIActivityViewController(activityItems: [file], applicationActivities: nil)
        share.popoverPresentationController?.sourceView = presenter.view
        share.popoverPresentationController?.sourceRect = CGRect(
            x: presenter.view.bounds.midX, y: presenter.view.bounds.midY, width: 0, height: 0)
        presenter.present(share, animated: true)
    }

    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        destinations[download] = nil
    }
}
