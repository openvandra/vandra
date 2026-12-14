import AppKit
import Testing

@testable import Vandra

@MainActor
@Test func titlebarCenterUsesTheParentsCoordinates() {
    let bar = NSView(frame: NSRect(x: 0, y: 100, width: 400, height: 40))
    let parent = NSView(frame: NSRect(x: 0, y: 5, width: 90, height: 30))
    bar.addSubview(parent)
    #expect(buttonOriginY(height: 14, parent: parent, bar: bar) == 8)
}
