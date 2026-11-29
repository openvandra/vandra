import Foundation

/// openRoute is the page's address for a link the app was given, scanned
/// or pasted: the text as it is, in #/open/, for the page to read. The app
/// reads nothing of it, so a new kind of link needs no new app.
func openRoute(_ text: String) -> URL? {
    guard !text.isEmpty, text.utf8.count <= 4096 else { return nil }
    // Everything but unreserved ASCII is escaped: the route goes into the
    // page's address and nothing else.
    let safe = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
    guard let escaped = text.addingPercentEncoding(withAllowedCharacters: safe) else { return nil }
    return URL(string: "\(LocalOrigin.url.absoluteString)#/open/\(escaped)")
}
