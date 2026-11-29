import Foundation

struct AppKey: Decodable {
    let pkcs8: String
    let publicKey: String
    let network: String
    let node: String
    let url: URL
    /// records are the roster records, base64, that admit the key.
    let records: [String]

    enum CodingKeys: String, CodingKey {
        case pkcs8, network, node, url, records
        case publicKey = "public"
    }

    var deviceKey: [String: Any] {
        ["pkcs8": pkcs8, "public": publicKey, "network": network, "node": node, "records": records]
    }
}
