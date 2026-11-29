import AVFoundation
import UIKit
import VisionKit

@MainActor
final class PairController {
    private weak var presenter: UIViewController?
    private let paired: (URL) -> Void

    init(presenter: UIViewController, paired: @escaping (URL) -> Void) {
        self.presenter = presenter
        self.paired = paired
    }

    func paste() {
        let alert = UIAlertController(title: "Pair with a Node", message: "Paste an invite link from Vandra on your computer.", preferredStyle: .alert)
        alert.addTextField { field in
            field.placeholder = "https://…"
            field.keyboardType = .URL
            field.autocapitalizationType = .none
            field.autocorrectionType = .no
            field.isSecureTextEntry = true
            field.textContentType = .URL
        }
        alert.addAction(UIAlertAction(title: "Cancel", style: .cancel))
        alert.addAction(UIAlertAction(title: "Pair", style: .default) { [weak self, weak alert] _ in
            self?.accept(alert?.textFields?.first?.text ?? "")
        })
        presenter?.present(alert, animated: true)
    }

    func scan() {
        guard DataScannerViewController.isSupported else { return unavailable() }
        AVCaptureDevice.requestAccess(for: .video) { [weak self] granted in
            DispatchQueue.main.async {
                guard let self else { return }
                guard granted, DataScannerViewController.isAvailable else { return self.unavailable() }
                let scanner = ScannerController()
                scanner.onLink = { [weak self] text in self?.accept(text) }
                scanner.onFailure = { [weak self] in self?.unavailable() }
                self.presenter?.present(UINavigationController(rootViewController: scanner), animated: true)
            }
        }
    }

    /// accept hands a scanned or pasted link to the page, which says
    /// whether it is one to pair by.
    private func accept(_ text: String) {
        guard let page = openRoute(text.trimmingCharacters(in: .whitespacesAndNewlines)) else { return }
        paired(page)
    }

    private func unavailable() {
        error("QR scanning unavailable", "This device cannot scan right now. Use Pair → Paste link instead. If camera access is disabled, you can enable it in Settings.")
    }

    private func error(_ title: String, _ message: String) {
        let alert = UIAlertController(title: title, message: message, preferredStyle: .alert)
        alert.addAction(UIAlertAction(title: "OK", style: .default))
        presenter?.present(alert, animated: true)
    }
}
