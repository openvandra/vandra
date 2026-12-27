import AVFoundation
import UIKit
import VisionKit

typealias ScanAnswer = @convention(c) (UnsafePointer<CChar>?, Int32) -> Void

@MainActor
private enum ScanSession {
    static var callback: ScanAnswer?
    static weak var controller: UIViewController?
    static var generation = 0

    static func finish(_ text: String? = nil, code: Int32 = 0) {
        guard let answer = callback else { return }
        callback = nil
        generation += 1
        let presented = controller
        controller = nil
        let reply = {
            if let text { text.withCString { answer($0, code) } }
            else { answer(nil, code) }
        }
        if let presented { presented.dismiss(animated: true, completion: reply) }
        else { reply() }
    }
    static func start(_ answer: @escaping ScanAnswer) {
        guard callback == nil else { answer(nil, 4); return }
        callback = answer
        generation += 1
        let started = generation
        guard #available(iOS 16.0, *), DataScannerViewController.isSupported else {
            finish(code: 1); return
        }
        AVCaptureDevice.requestAccess(for: .video) { granted in
            DispatchQueue.main.async {
                guard callback != nil, generation == started else { return }
                guard granted else { finish(code: 2); return }
                guard DataScannerViewController.isAvailable else { finish(code: 1); return }
                guard let scene = UIApplication.shared.connectedScenes.compactMap({ $0 as? UIWindowScene }).first(where: { $0.activationState == .foregroundActive }),
                      let window = scene.windows.first(where: \.isKeyWindow),
                      var presenter = window.rootViewController else { finish(code: 4); return }
                while let next = presenter.presentedViewController { presenter = next }
                let scanner = NativeScanner()
                let navigation = UINavigationController(rootViewController: scanner)
                navigation.modalPresentationStyle = .fullScreen
                controller = navigation
                presenter.present(navigation, animated: true)
            }
        }
    }
}

@available(iOS 16.0, *)
private final class NativeScanner: UIViewController, DataScannerViewControllerDelegate {
    private let scanner = DataScannerViewController(
        recognizedDataTypes: [.barcode(symbologies: [.qr])],
        recognizesMultipleItems: false,
        isHighFrameRateTrackingEnabled: false,
        isHighlightingEnabled: true)
    override func viewDidLoad() {
        super.viewDidLoad()
        title = "Scan pairing QR code"
        navigationItem.leftBarButtonItem = UIBarButtonItem(systemItem: .cancel, primaryAction: UIAction { _ in ScanSession.finish() })
        scanner.delegate = self
        addChild(scanner)
        scanner.view.frame = view.bounds
        scanner.view.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(scanner.view)
        scanner.didMove(toParent: self)
    }
    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        do { try scanner.startScanning() } catch { ScanSession.finish(code: 4) }
    }
    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        scanner.stopScanning()
    }
    func dataScanner(_ scanner: DataScannerViewController, didAdd added: [RecognizedItem], allItems: [RecognizedItem]) {
        for item in added { accept(item) }
    }
    func dataScanner(_ scanner: DataScannerViewController, didTapOn item: RecognizedItem) { accept(item) }
    func dataScanner(_ scanner: DataScannerViewController, becameUnavailableWithError error: DataScannerViewController.ScanningUnavailable) {
        ScanSession.finish(code: 4)
    }
    private func accept(_ item: RecognizedItem) {
        guard case .barcode(let code) = item, let text = code.payloadStringValue else { return }
        guard text.utf8.count <= 16 * 1024 else { ScanSession.finish(code: 3); return }
        ScanSession.finish(text)
    }
}

@_cdecl("vandra_scan_start")
func vandraScanStart(_ answer: @escaping ScanAnswer) {
    DispatchQueue.main.async { ScanSession.start(answer) }
}
@_cdecl("vandra_scan_cancel")
func vandraScanCancel() {
    DispatchQueue.main.async { ScanSession.finish() }
}
