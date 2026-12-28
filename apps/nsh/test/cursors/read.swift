
// Linked only into the disposable macOS test host.
@_cdecl("test_cursor")
public func testCursor() -> Int32 {
    let sample: () -> Int32 = {
        let cursor = NSCursor.current
        if cursor == .arrow { return 0 }
        if cursor == .pointingHand { return 1 }
        if cursor == .iBeam { return 2 }
        if cursor == .operationNotAllowed { return 3 }
        if cursor == .resizeLeftRight { return 4 }
        if #available(macOS 15, *), cursor == .zoomIn { return 5 }
        if #available(macOS 15, *), cursor == .zoomOut { return 6 }
        if cursor == .openHand { return 7 }
        return 8
    }
    return Thread.isMainThread ? sample() : DispatchQueue.main.sync(execute: sample)
}
