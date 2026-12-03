import Foundation

/// Where Finder shows a path the page names: a folder in a window of its
/// own, anything else (an app or another package included) selected in its
/// folder's. Neither opens or launches what is there, whatever it has
/// become by the time Finder looks, so a page may ask for any path.
enum LocalTarget: Equatable {
    case folder(String)
    case item(String)
}

func localTarget(_ path: String) -> LocalTarget? {
    guard path.hasPrefix("/"), !path.hasPrefix("//"), path.utf8.count <= 4096,
        !path.unicodeScalars.contains(where: { $0.value == 0 })
    else { return nil }
    // Without the file system: looking up a path under /net or /Network
    // mounts a server's share. A URL made without `isDirectory` would stat
    // the path to find out.
    let plain = URL(fileURLWithPath: path, isDirectory: false).standardized.path
    guard !["/net", "/network"].contains(where: { mounts in
        let lower = plain.lowercased()
        return lower == mounts || lower.hasPrefix(mounts + "/")
    })
    else { return nil }

    guard
        let values = try? URL(fileURLWithPath: plain, isDirectory: false).resourceValues(forKeys: [
            .isDirectoryKey, .isPackageKey,
        ])
    else { return nil }
    return values.isDirectory == true && values.isPackage != true ? .folder(plain) : .item(plain)
}
