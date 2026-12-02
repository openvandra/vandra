import Foundation
import Testing

@testable import Vandra

@Test func openTakesOnlyAnApplicationOrAPlainFolderAndRevealsTheRest() throws {
    let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    defer { try? FileManager.default.removeItem(at: dir) }
    let bundle = dir.appendingPathComponent("Example App.app")
    let contents = bundle.appendingPathComponent("Contents")
    try FileManager.default.createDirectory(at: contents, withIntermediateDirectories: true)
    let info = try PropertyListSerialization.data(
        fromPropertyList: ["CFBundlePackageType": "APPL", "CFBundleIdentifier": "example.fixture"],
        format: .xml, options: 0
    )
    try info.write(to: contents.appendingPathComponent("Info.plist"))
    let impostor = dir.appendingPathComponent("Document.app")
    try Data().write(to: impostor)
    let folder = dir.appendingPathComponent("plain folder")
    try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: true)
    let plugin = dir.appendingPathComponent("Example.saver")
    try FileManager.default.createDirectory(at: plugin, withIntermediateDirectories: true)
    let file = dir.appendingPathComponent("notes.txt")
    try Data().write(to: file)

    #expect(localTarget(bundle.path) == .application(bundle.resolvingSymlinksInPath()))
    #expect(localTarget(folder.path) == .folder(folder.resolvingSymlinksInPath()))
    #expect(localTarget(impostor.path) == .reveal(impostor.resolvingSymlinksInPath()))
    #expect(localTarget(plugin.path) == .reveal(plugin.resolvingSymlinksInPath()))
    #expect(localTarget(file.path) == .reveal(file.resolvingSymlinksInPath()))
    #expect(localTarget(dir.appendingPathComponent("Missing.app").path) == nil)
    #expect(localTarget("Example App.app") == nil)
    #expect(localTarget("file:///Example.app") == nil)
    #expect(localTarget("//host/Example.app") == nil)
}
