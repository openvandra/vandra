import Foundation
import Testing

@testable import Vandra

@Test @MainActor func aLateProbeCannotReplaceTheCurrentLink() async throws {
    let fm = FileManager.default
    let dir = fm.temporaryDirectory.appendingPathComponent(UUID().uuidString)
    try fm.createDirectory(at: dir, withIntermediateDirectories: true)
    defer { try? fm.removeItem(at: dir) }
    // Hold the first app-key probe until its replacement is in flight.
    let binary = dir.appendingPathComponent("helper")
    try Data("""
        #!/bin/sh
        cd "$3" || exit 1
        if mkdir first 2>/dev/null; then
            node=previous
            i=0
            while [ ! -f release ] && [ "$i" -lt 200 ]; do
                sleep 0.02
                i=$((i + 1))
            done
        else
            node=current
            touch release
            sleep 0.2
        fi
        echo '{"pkcs8":"","public":"","network":"","node":"'"$node"'","url":"http://localhost","records":[]}'
        """.utf8).write(to: binary)
    try fm.setAttributes([.posixPermissions: 0o700], ofItemAtPath: binary.path)
    let node = Node(binary: binary, dir: dir, scratch: nil, logs: dir, listen: "", agents: "")
    var opened: [String] = []
    node.onLink = { opened.append($0.node) }
    node.start()
    let first = dir.appendingPathComponent("first").path
    for _ in 0..<200 where !fm.fileExists(atPath: first) {
        try await Task.sleep(for: .milliseconds(20))
    }
    try #require(fm.fileExists(atPath: first))
    await withCheckedContinuation { done in node.drainThenDetach { done.resume() } }
    node.start()
    for _ in 0..<200 where !opened.contains("current") {
        try await Task.sleep(for: .milliseconds(20))
    }
    #expect(opened == ["current"])
}
