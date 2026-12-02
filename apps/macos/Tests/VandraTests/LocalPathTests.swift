import Foundation
import Testing

@testable import Vandra

@Test func showOpensNothingAndOnlyRootsAPlainFolder() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    // An app an agent could write: a bundle with a script of its own.
    let bundle = dir.appendingPathComponent("Example App.app")
    let contents = bundle.appendingPathComponent("Contents")
    try FileManager.default.createDirectory(
        at: contents.appendingPathComponent("MacOS"), withIntermediateDirectories: true)
    let info = try PropertyListSerialization.data(
        fromPropertyList: [
            "CFBundlePackageType": "APPL", "CFBundleIdentifier": "example.fixture",
            "CFBundleExecutable": "run",
        ],
        format: .xml, options: 0
    )
    try info.write(to: contents.appendingPathComponent("Info.plist"))
    try Data("#!/bin/sh\n".utf8).write(to: contents.appendingPathComponent("MacOS/run"))
    let folder = dir.appendingPathComponent("plain folder")
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
    let plugin = dir.appendingPathComponent("Example.saver")
    try FileManager.default.createDirectory(at: plugin, withIntermediateDirectories: true)
    let file = dir.appendingPathComponent("build.zip")
    try Data().write(to: file)

    #expect(localTarget(bundle.path) == .item(bundle.path))
    #expect(localTarget(plugin.path) == .item(plugin.path))
    #expect(localTarget(file.path) == .item(file.path))
    #expect(localTarget(folder.path) == .folder(folder.path))
    #expect(localTarget(folder.path + "/") == .folder(folder.path))
    #expect(localTarget(dir.appendingPathComponent("Missing.app").path) == nil)
}

@Test func showRefusesWhatIsNotALocalPath() {
    for path in [
        "Example App.app", "file:///Example.app", "//host/Example.app",
        "/net/host/share", "/Network/Servers/host", "/NET/host", "/tmp/../net/host",
    ] {
        #expect(localTarget(path) == nil, "\(path)")
    }
}
