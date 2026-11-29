import Foundation

/// safeFileName is name as a file in a folder may be called: no folders of
/// its own, no control characters, and not empty.
func safeFileName(_ name: String) -> String {
    let cleaned = String(
        String.UnicodeScalarView(
            name.unicodeScalars
                .filter { !($0.value < 0x20 || (0x7f...0x9f).contains($0.value)) }
                .map { $0 == "/" || $0 == ":" ? "-" : $0 })
    ).trimmingCharacters(in: .whitespaces)
    return cleaned.isEmpty || cleaned == "." || cleaned == ".." ? "Download" : String(cleaned.prefix(200))
}

/// uniqueFile is name in folder or, where taken says it is taken, the
/// first of "name 2.ext", "name 3.ext", … that is not.
func uniqueFile(in folder: URL, named name: String, taken: (String) -> Bool) -> URL {
    let ns = name as NSString
    let ext = ns.pathExtension
    let stem = ext.isEmpty ? name : ns.deletingPathExtension
    var candidate = name
    var n = 2
    while taken(candidate) {
        candidate = ext.isEmpty ? "\(stem) \(n)" : "\(stem) \(n).\(ext)"
        n += 1
    }
    return folder.appendingPathComponent(candidate)
}
