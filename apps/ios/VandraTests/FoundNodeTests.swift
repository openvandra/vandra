import XCTest
@testable import Vandra

final class FoundNodeTests: XCTestCase {
    private let net = String(repeating: "ab", count: 32)
    private let key = String(repeating: "cd", count: 32)
    private let home = FoundNode.Local(address: FoundNode.ipv4("192.168.1.30")!, bits: 24)

    private func txt(_ extra: [String: String] = [:]) -> [String: Data] {
        ["v": "1", "net": net, "key": key, "name": "Studio Mac"].merging(extra) { $1 }.mapValues { Data($0.utf8) }
    }

    func testTakesTheAddressOnThePhonesOwnNetwork() {
        let found = FoundNode.from(txt(["addrs": "172.17.0.1,192.168.1.20"]), port: 7878, resolved: [], local: [home])
        XCTAssertEqual(found?.address, "192.168.1.20:7878")
        // Elsewhere, the first local address listed.
        let away = FoundNode.from(txt(["addrs": "8.8.8.8,172.17.0.1,192.168.1.20"]), port: 7878, resolved: [], local: [])
        XCTAssertEqual(away?.address, "172.17.0.1:7878")
        // An address only resolved still counts.
        let resolved = FoundNode.from(txt(), port: 7878, resolved: [FoundNode.ipv4("10.0.0.5")!], local: [home])
        XCTAssertEqual(resolved?.address, "10.0.0.5:7878")
    }

    func testRejectsWhatIsNotAWellFormedAdvertisement() {
        let addrs = ["addrs": "192.168.1.20"]
        for bad in [
            txt(addrs.merging(["v": "2"]) { $1 }),
            txt(addrs.merging(["net": String(repeating: "AB", count: 32)]) { $1 }),
            txt(addrs.merging(["key": "cd"]) { $1 }),
            txt(addrs.merging(["name": "\u{7}"]) { $1 }),
            txt(["addrs": "8.8.8.8,999.1.1.1,studio.local"]),
        ] {
            XCTAssertNil(FoundNode.from(bad, port: 7878, resolved: [], local: [home]))
        }
        XCTAssertNil(FoundNode.from(txt(addrs), port: 0, resolved: [], local: [home]))
    }

    func testListsAtMostTwelveAddresses() {
        let many = Array(repeating: "8.8.8.8", count: 12) + ["192.168.1.20"]
        XCTAssertNil(FoundNode.from(txt(["addrs": many.joined(separator: ",")]), port: 7878, resolved: [], local: [home]))
    }

    func testSpellsNamesSafelyForThePage() throws {
        let found = try XCTUnwrap(FoundNode.from(
            txt(["addrs": "192.168.1.20", "name": "a\"b\\c\u{1}", "network": "Home"]),
            port: 7878, resolved: [], local: [home]))
        let body = try JSONSerialization.jsonObject(with: Data(FoundNode.json([found]).utf8)) as? [String: Any]
        XCTAssertEqual(body?["kind"] as? String, "nearby")
        let node = (body?["nodes"] as? [[String: String]])?.first
        XCTAssertEqual(node, ["network": net, "key": key, "name": "a\"b\\c", "networkName": "Home",
                              "address": "192.168.1.20:7878"])
    }
}
