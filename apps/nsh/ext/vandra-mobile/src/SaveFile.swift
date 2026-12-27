import AppKit
import Foundation

// The destination comes only from NSSavePanel, never from JavaScript.
@_cdecl("vandra_save_file")
public func vandraSaveFile(_ name: UnsafePointer<CChar>, _ bytes: UnsafePointer<UInt8>, _ length: Int) -> Int32 {
    let filename = String(cString: name)
    let data = Data(bytes: bytes, count: length)
    let ready = DispatchSemaphore(value: 0)
    let lock = NSLock()
    var selected: URL?
    var expired = false
    var panel: NSSavePanel?
    DispatchQueue.main.async {
        lock.lock()
        let cancelled = expired
        lock.unlock()
        if cancelled { return }
        NSApp.activate(ignoringOtherApps: true)
        let picker = NSSavePanel()
        panel = picker
        picker.nameFieldStringValue = filename
        picker.canCreateDirectories = true
        picker.begin { response in
            lock.lock()
            if !expired && response == .OK { selected = picker.url }
            lock.unlock()
            panel = nil
            ready.signal()
        }
    }
    if ready.wait(timeout: .now() + 120) == .timedOut {
        lock.lock()
        expired = true
        lock.unlock()
        DispatchQueue.main.async { panel?.cancel(nil) }
        return 2
    }
    lock.lock()
    let destination = selected
    lock.unlock()
    guard let destination else { return 0 }
    let scoped = destination.startAccessingSecurityScopedResource()
    defer { if scoped { destination.stopAccessingSecurityScopedResource() } }
    do {
        try data.write(to: destination, options: .atomic)
        return 1
    } catch { return 3 }
}
