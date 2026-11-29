import Foundation

// This port is part of the device identity: changing it loses the web data origin.
enum LocalOrigin {
    static let port: UInt16 = 47_878
    static let url = URL(string: "http://127.0.0.1:\(port)/")!
}
