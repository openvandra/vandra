import Foundation

/// What vertical-bar.test.ts sees the app send, read as the bar reads it.
@main
struct BarShowsCheck {
    static func main() throws {
        let sent = try String(contentsOfFile: CommandLine.arguments[1], encoding: .utf8)
        guard let shows = try BarShows.read(sent) else { fatalError("the bar went away") }
        precondition(shows.turn == 1 && shows.area == "projects" && shows.panel == .none && !shows.projects)
        precondition(shows.names.panel == "Side panel" && shows.menu.first?.id == "providers")

        // The app takes the bar away: read as that, not as something unreadable.
        let gone = try BarShows.read("null")
        precondition(gone == nil)
        for broken in ["", "{", "{}", "[]"] {
            do {
                _ = try BarShows.read(broken)
                fatalError("read \(broken)")
            } catch is DecodingError {}
        }
        print("The bar's state, its going away and unreadable text passed")
    }
}
