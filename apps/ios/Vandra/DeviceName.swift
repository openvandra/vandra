import Foundation

/// DeviceName is what the app calls this phone when it pairs, as the page
/// reads it before it runs.
enum DeviceName {
    static func script(_ name: String) -> String {
        let quoted = (try? JSONEncoder().encode(name)).flatMap { String(data: $0, encoding: .utf8) } ?? "\"\""
        return "window.vandraDevice = \(quoted);"
    }
}
