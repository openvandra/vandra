import Foundation
import Testing

@testable import Vandra

@Test func copyTakesOnlyTheNodePagesOwnBlobs() {
    let node = URL(string: "http://127.0.0.1:7878")!
    #expect(pageBlob("blob:http://127.0.0.1:7878/0b5e6c1a-0000-4000-8000-000000000000", of: node) != nil)
    #expect(pageBlob("blob:http://127.0.0.1:7879/0b5e6c1a-0000-4000-8000-000000000000", of: node) == nil)
    #expect(pageBlob("blob:https://example.com/0b5e6c1a-0000-4000-8000-000000000000", of: node) == nil)
    #expect(pageBlob("file:///etc/passwd", of: node) == nil)
    #expect(pageBlob("http://127.0.0.1:7878/blob", of: node) == nil)
}
