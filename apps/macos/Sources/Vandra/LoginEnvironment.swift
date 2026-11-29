import Foundation

/// loginPath is the PATH the user's login shell sets up. An app started
/// from Finder gets a bare one, which finds neither claude nor codex.
func loginPath() -> String? {
    let shell = ProcessInfo.processInfo.environment["SHELL"] ?? "/bin/zsh"
    let marker = "__vandra_path__"
    let p = Process()
    p.executableURL = URL(fileURLWithPath: shell)
    p.arguments = ["-l", "-i", "-c", "printf '\(marker)%s' \"$PATH\""]
    let out = Pipe()
    p.standardOutput = out
    p.standardError = FileHandle.nullDevice
    p.standardInput = FileHandle.nullDevice
    do { try p.run() } catch { return nil }
    // An interactive shell that waits on something is given up on.
    let deadline = Date().addingTimeInterval(5)
    while p.isRunning && Date() < deadline { usleep(50_000) }
    if p.isRunning {
        p.terminate()
        return nil
    }
    let text = String(decoding: out.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
    guard let r = text.range(of: marker, options: .backwards) else { return nil }
    let path = text[r.upperBound...].trimmingCharacters(in: .whitespacesAndNewlines)
    return path.isEmpty ? nil : path
}
