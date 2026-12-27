import AppKit
import Foundation
import ImageIO

// The paths come only from NSOpenPanel: those the user chose, each ended by a
// zero byte. The caller frees them.
@_cdecl("vandra_open_files")
public func vandraOpenFiles(_ length: UnsafeMutablePointer<Int>) -> UnsafeMutablePointer<UInt8>? {
    let ready = DispatchSemaphore(value: 0)
    var chosen = Data()
    DispatchQueue.main.async {
        NSApp.activate(ignoringOtherApps: true)
        let panel = NSOpenPanel()
        panel.canChooseFiles = true
        panel.canChooseDirectories = false
        panel.allowsMultipleSelection = true
        panel.begin { response in
            if response == .OK {
                for url in panel.urls {
                    chosen.append(contentsOf: url.path.utf8)
                    chosen.append(0)
                }
            }
            ready.signal()
        }
    }
    ready.wait()
    length.pointee = chosen.count
    guard !chosen.isEmpty, let bytes = malloc(chosen.count) else { return nil }
    let out = bytes.assumingMemoryBound(to: UInt8.self)
    chosen.copyBytes(to: out, count: chosen.count)
    return out
}

// A streamed photo is never copied in full to JavaScript. Called off the UI thread.
@_cdecl("vandra_file_preview")
public func vandraFilePreview(_ path: UnsafePointer<CChar>) -> UnsafeMutablePointer<CChar>? {
    autoreleasepool {
        let url = URL(fileURLWithPath: String(cString: path))
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: 192,
            kCGImageSourceShouldCache: false,
        ]
        let data = NSMutableData()
        guard let source = CGImageSourceCreateWithURL(url as CFURL, nil),
              let tile = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary),
              let output = CGImageDestinationCreateWithData(data as CFMutableData, "public.png" as CFString, 1, nil)
        else { return nil }
        CGImageDestinationAddImage(output, tile, nil)
        guard CGImageDestinationFinalize(output) else { return nil }
        return strdup("data:image/png;base64," + data.base64EncodedString())
    }
}
