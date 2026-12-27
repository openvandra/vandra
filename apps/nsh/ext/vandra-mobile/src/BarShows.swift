import Foundation

/// What the app says the bar's buttons show.
struct BarShows: Decodable {
    enum Panel: String, Decodable { case none, closed, open }
    enum Scheme: String, Decodable { case system, light, dark }
    /// A line of the menu: an action, or one of a group to choose from.
    struct Line: Decodable {
        let id: String
        let label: String
        let group: String?
        let checked: Bool?
    }
    /// The buttons' names, in the app's language.
    struct Names: Decodable {
        let more, settings, usage, network, panel, back, forward, projects: String
    }

    /// Which time the bar is up, by the app's count: a touch says it back.
    let turn: Int
    let area: String
    let projects: Bool
    let panel: Panel
    let back: Bool
    let forward: Bool
    let scheme: Scheme
    let names: Names
    let menu: [Line]

    /// Nil for `null`, which takes the bar away; what cannot be read throws.
    /// Not with `try?`: it makes one nil of the two.
    static func read(_ text: String) throws -> BarShows? {
        try JSONDecoder().decode(BarShows?.self, from: Data(text.utf8))
    }
}
