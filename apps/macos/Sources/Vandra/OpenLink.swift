import Foundation

/// openRoute is the web app's route for a vandra:// link the app was
/// opened with: the link as it is, in #/open/, for the page to read. The
/// app reads nothing of it, so a new kind of link needs no new app.
func openRoute(_ link: URL) -> String? {
    let text = link.absoluteString
    guard text.utf8.count <= 4096, link.scheme?.lowercased() == "vandra" else { return nil }
    return "#/open/" + escaped(text)
}

/// joinRoute is the first launch's route that joins by link at once, as
/// the page asks once the person chose to have this machine join.
func joinRoute(_ link: String) -> String { "#/join/" + escaped(link) }

/// Everything but unreserved ASCII is escaped: the route goes into the
/// page's address and nothing else.
private func escaped(_ s: String) -> String {
    let safe = CharacterSet(charactersIn: "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-._~")
    return s.addingPercentEncoding(withAllowedCharacters: safe) ?? ""
}
