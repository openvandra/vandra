import UIKit
import VisionKit

final class ScannerController: UIViewController, DataScannerViewControllerDelegate {
    var onLink: ((String) -> Void)?
    var onFailure: (() -> Void)?
    private var finished = false
    private let scanner = DataScannerViewController(
        recognizedDataTypes: [.barcode(symbologies: [.qr])],
        recognizesMultipleItems: false,
        isHighFrameRateTrackingEnabled: false,
        isHighlightingEnabled: true)

    override func viewDidLoad() {
        super.viewDidLoad()
        title = "Scan QR code"
        navigationItem.leftBarButtonItem = UIBarButtonItem(systemItem: .cancel, primaryAction: UIAction { [weak self] _ in
            self?.dismiss(animated: true)
        })
        scanner.delegate = self
        addChild(scanner)
        scanner.view.frame = view.bounds
        scanner.view.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(scanner.view)
        scanner.didMove(toParent: self)
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        do { try scanner.startScanning() } catch { fail() }
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        scanner.stopScanning()
    }

    func dataScanner(_ dataScanner: DataScannerViewController, didAdd addedItems: [RecognizedItem], allItems: [RecognizedItem]) {
        for item in addedItems { accept(item) }
    }

    func dataScanner(_ dataScanner: DataScannerViewController, didTapOn item: RecognizedItem) { accept(item) }

    func dataScanner(_ dataScanner: DataScannerViewController, becameUnavailableWithError error: DataScannerViewController.ScanningUnavailable) {
        fail()
    }

    private func accept(_ item: RecognizedItem) {
        guard !finished, case .barcode(let code) = item, let text = code.payloadStringValue else { return }
        finished = true
        scanner.stopScanning()
        let onLink = self.onLink
        dismiss(animated: true) { onLink?(text) }
    }

    private func fail() {
        guard !finished else { return }
        finished = true
        scanner.stopScanning()
        let onFailure = self.onFailure
        dismiss(animated: true) { onFailure?() }
    }
}
