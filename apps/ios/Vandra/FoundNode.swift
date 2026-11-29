import Foundation

/// FoundNode is a Node advertising itself on the local network, as the page
/// takes it to knock on: its Network, key and name, at an IPv4 address and
/// port this phone can reach.
struct FoundNode: Equatable, Encodable {
    let network: String
    let key: String
    let name: String
    let networkName: String?
    let address: String

    /// A local network this phone is on: its address and prefix length.
    struct Local: Equatable {
        let address: UInt32
        let bits: Int
    }

    /// The advertisement lists at most this many addresses.
    private static let maxListed = 12
    private static let maxName = 64

    /// from reads an advertisement's TXT entries; of the addresses it lists
    /// and those resolved, it takes one on a network this phone is on, or
    /// failing that the first on any local network.
    static func from(_ txt: [String: Data], port: Int, resolved: [UInt32], local: [Local]) -> FoundNode? {
        func text(_ field: String) -> String? { txt[field].flatMap { String(data: $0, encoding: .utf8) } }
        guard text("v") == "1", (1...65535).contains(port),
              let network = text("net").flatMap(hex32), let key = text("key").flatMap(hex32),
              let name = text("name").map(clean), !name.isEmpty else { return nil }
        let networkName = text("network").map(clean).flatMap { $0.isEmpty ? nil : $0 }
        let listed = (text("addrs") ?? "").split(separator: ",", omittingEmptySubsequences: false)
            .prefix(maxListed).compactMap { ipv4(String($0)) }
        let lan = (listed + resolved).filter(isLan)
        guard let addr = lan.first(where: { a in local.contains { on(a, $0) } }) ?? lan.first else { return nil }
        return FoundNode(network: network, key: key, name: name, networkName: networkName,
                         address: "\(dotted(addr)):\(port)")
    }

    /// json is the message that tells the page the Nodes found, as the
    /// Android app sends it.
    static func json(_ nodes: [FoundNode]) -> String {
        struct Message: Encodable {
            let kind = "nearby"
            let nodes: [FoundNode]
        }
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.sortedKeys, .withoutEscapingSlashes]
        return (try? encoder.encode(Message(nodes: nodes))).flatMap { String(data: $0, encoding: .utf8) }
            ?? #"{"kind":"nearby","nodes":[]}"#
    }

    static func ipv4(_ s: String) -> UInt32? {
        let parts = s.split(separator: ".", omittingEmptySubsequences: false)
        guard parts.count == 4 else { return nil }
        var v: UInt32 = 0
        for p in parts {
            guard !p.isEmpty, p.count <= 3, p.allSatisfy({ ("0"..."9").contains($0) }),
                  let n = UInt32(p), n <= 255 else { return nil }
            v = v << 8 | n
        }
        return v
    }

    private static func hex32(_ s: String) -> String? {
        s.utf8.count == 64 && s.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }) ? s : nil
    }

    private static func dotted(_ a: UInt32) -> String {
        [24, 16, 8, 0].map { String(a >> $0 & 0xff) }.joined(separator: ".")
    }

    private static func inPrefix(_ a: UInt32, _ net: UInt32, _ bits: Int) -> Bool {
        let mask: UInt32 = bits <= 0 ? 0 : bits >= 32 ? .max : ~(UInt32.max >> bits)
        return a & mask == net & mask
    }

    /// on says a is a host on l: a network's own address names none.
    private static func on(_ a: UInt32, _ l: Local) -> Bool {
        inPrefix(a, l.address, l.bits) && (a != l.address || l.bits >= 31)
    }

    /// isLan is a private, link-local or shared address, as Nodes serve.
    private static func isLan(_ a: UInt32) -> Bool {
        inPrefix(a, 0x0a00_0000, 8) || inPrefix(a, 0xac10_0000, 12) || inPrefix(a, 0xc0a8_0000, 16)
            || inPrefix(a, 0xa9fe_0000, 16) || inPrefix(a, 0x6440_0000, 10)
    }

    /// clean keeps a name to what can be shown: no control characters, and
    /// not too long.
    private static func clean(_ s: String) -> String {
        let kept = String(String.UnicodeScalarView(s.unicodeScalars.filter {
            !($0.value < 0x20 || (0x7f...0x9f).contains($0.value))
        }))
        return String(kept.trimmingCharacters(in: .whitespacesAndNewlines).prefix(maxName))
    }
}
