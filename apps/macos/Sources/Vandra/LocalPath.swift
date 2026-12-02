import Foundation

/// What a press on a path does. Only an application and a plain folder are
/// opened; anything else, which opening could run or install, is shown in
/// Finder, selected.
enum LocalTarget: Equatable {
    case application(URL)
    case folder(URL)
    case reveal(URL)
}

func localTarget(_ path: String) -> LocalTarget? {
    guard path.hasPrefix("/"), !path.hasPrefix("//"), path.utf8.count <= 4096,
        !path.unicodeScalars.contains(where: { $0.value == 0 })
    else { return nil }

    let file = URL(fileURLWithPath: path).resolvingSymlinksInPath()
    guard
        let values = try? file.resourceValues(forKeys: [
            .isApplicationKey, .isDirectoryKey, .isPackageKey,
        ])
    else { return nil }
    guard values.isDirectory == true else { return .reveal(file) }
    if file.pathExtension.lowercased() == "app", values.isApplication == true {
        return .application(file)
    }
    return values.isPackage == true ? .reveal(file) : .folder(file)
}
