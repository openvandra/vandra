import AppKit
import Security

/// Updates notices a new version installed in place of this app, as an
/// updater or a build does, and calls onUpdate on the main queue once it is
/// whole and signed.
final class Updates {
    var onUpdate: (URL) -> Void = { _ in }

    private let bundle = Bundle.main.bundleURL
    private let running: [UInt64]?
    private var timer: Timer?
    /// The new version seen at the last look, which must be seen again
    /// before it is taken: one being written may look whole for a moment.
    private var seen: [UInt64]?

    init() {
        running = Self.identity(of: Bundle.main.bundleURL)
    }

    func start() {
        let timer = Timer.scheduledTimer(withTimeInterval: 3, repeats: true) { [weak self] _ in self?.look() }
        // A Node startup alert can stay open indefinitely on a background Mac.
        RunLoop.main.add(timer, forMode: .modalPanel)
        self.timer = timer
    }

    private func look() {
        guard let now = Self.identity(of: bundle), now != running, Self.signed(bundle) else {
            seen = nil
            return
        }
        guard seen == now else {
            seen = now
            return
        }
        timer?.invalidate()
        onUpdate(bundle)
    }

    /// identity names the app's executable and its Node's as files: a new
    /// version is a new file, of either alone where the other is unchanged.
    private static func identity(of bundle: URL) -> [UInt64]? {
        var files: [UInt64] = []
        for path in ["Contents/MacOS/Vandra", "Contents/Helpers/vandra"] {
            let attributes = try? FileManager.default.attributesOfItem(atPath: bundle.appendingPathComponent(path).path)
            guard let file = attributes?[.systemFileNumber] as? UInt64 else { return nil }
            files.append(file)
        }
        return files
    }

    private static func signed(_ bundle: URL) -> Bool {
        var code: SecStaticCode?
        guard SecStaticCodeCreateWithPath(bundle as CFURL, [], &code) == errSecSuccess, let code else { return false }
        return SecStaticCodeCheckValidity(code, SecCSFlags(rawValue: kSecCSCheckNestedCode), nil) == errSecSuccess
    }
}
