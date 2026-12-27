import Foundation
import Testing

@testable import Vandra

@Test func launchAgentConfigDetectsManagedDirectoryAndAliases() throws {
    let fm = FileManager.default
    let root = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try fm.createDirectory(at: root, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: root) }

    let dataDir = root.appendingPathComponent("state")
    try fm.createDirectory(at: dataDir, withIntermediateDirectories: true)
    let aliasParent = root.appendingPathComponent("alias")
    try fm.createSymbolicLink(at: aliasParent, withDestinationURL: root)
    let aliasedDir = aliasParent.appendingPathComponent("state")
    let otherDir = root.appendingPathComponent("other")
    try fm.createDirectory(at: otherDir, withIntermediateDirectories: true)

    let plistURL = root.appendingPathComponent("vandra.node.plist")
    #expect(!LaunchAgentConfig.manages(dir: dataDir, plistURL: plistURL))

    let plist: [String: Any] = [
        "Label": "vandra.node",
        "ProgramArguments": ["/opt/vandra/vandra", "node", "--dir", dataDir.path, "--invite=false"],
    ]
    let encoded = try PropertyListSerialization.data(fromPropertyList: plist, format: .xml, options: 0)
    try encoded.write(to: plistURL)

    #expect(LaunchAgentConfig.manages(dir: dataDir, plistURL: plistURL))
    #expect(LaunchAgentConfig.manages(dir: aliasedDir, plistURL: plistURL))
    #expect(!LaunchAgentConfig.manages(dir: otherDir, plistURL: plistURL))
}

@Test @MainActor func managedServiceModeConnectsOnlyAndNeverSpawns() async throws {
    let fm = FileManager.default
    let dir = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try fm.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: dir) }

    let spawnedMarker = dir.appendingPathComponent("spawned")
    let binary = dir.appendingPathComponent("helper")
    try Data("""
        #!/bin/sh
        if [ "$1" = "node" ]; then
            touch "\(spawnedMarker.path)"
            exit 0
        fi
        if [ "$1" = "app-key" ] && [ -f "\(dir.appendingPathComponent("online").path)" ]; then
            echo '{"pkcs8":"","public":"","network":"","node":"svc","url":"http://127.0.0.1:7878","records":[]}'
            exit 0
        fi
        exit 1
        """.utf8).write(to: binary)
    try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: binary.path)

    let node = Node(
        binary: binary, dir: dir, scratch: nil, logs: dir, listen: "127.0.0.1:7878", agents: "auto",
        serviceManaged: { true }
    )
    var failure: String?
    var linked: String?
    node.onFailure = { failure = $0 }
    node.onLink = { linked = $0.node }

    // Offline service: must report failure and never spawn a competing Node.
    node.start()
    for _ in 0..<200 where failure == nil {
        try await Task.sleep(for: .milliseconds(20))
    }
    #expect(failure?.contains("background service") == true)
    #expect(linked == nil)
    #expect(!fm.fileExists(atPath: spawnedMarker.path))

    // Online service: connects via app-key without spawning.
    try Data().write(to: dir.appendingPathComponent("online"))
    node.start()
    for _ in 0..<200 where linked == nil {
        try await Task.sleep(for: .milliseconds(20))
    }
    #expect(linked == "svc")
    #expect(!fm.fileExists(atPath: spawnedMarker.path))
}

@Test @MainActor func delayedRestartAfterServiceHandoffConnectsInsteadOfSpawning() async throws {
    let fm = FileManager.default
    let dir = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try fm.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: dir) }

    let spawnsFile = dir.appendingPathComponent("spawns")
    let binary = dir.appendingPathComponent("helper")
    try Data("""
        #!/bin/sh
        if [ "$1" = "node" ]; then
            echo spawn >> "\(spawnsFile.path)"
            exit 1
        fi
        if [ "$1" = "app-key" ] && [ -f "\(dir.appendingPathComponent("handoff").path)" ]; then
            echo '{"pkcs8":"","public":"","network":"","node":"svc-after-handoff","url":"http://127.0.0.1:7878","records":[]}'
            exit 0
        fi
        exit 1
        """.utf8).write(to: binary)
    try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: binary.path)

    var managed = false
    let node = Node(
        binary: binary, dir: dir, scratch: nil, logs: dir, listen: "127.0.0.1:7878", agents: "auto",
        serviceManaged: { managed }
    )
    var linked: String?
    node.onLink = { linked = $0.node }

    // Initial start spawns once (unmanaged) and exits; switch to service-managed
    // before the 1s backoff retry fires.
    node.start()
    for _ in 0..<200 where !fm.fileExists(atPath: spawnsFile.path) {
        try await Task.sleep(for: .milliseconds(20))
    }
    try #require(fm.fileExists(atPath: spawnsFile.path))
    managed = true
    try Data().write(to: dir.appendingPathComponent("handoff"))

    for _ in 0..<200 where linked == nil {
        try await Task.sleep(for: .milliseconds(25))
    }
    #expect(linked == "svc-after-handoff")
    let spawns = try String(contentsOf: spawnsFile, encoding: .utf8).split(separator: "\n")
    #expect(spawns.count == 1)
}
