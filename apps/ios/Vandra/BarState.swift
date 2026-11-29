import Foundation

/// BarState is what the page says the vertical bar's buttons show
/// (the page's shared/barMessage.ts).
struct BarState: Decodable, Equatable {
    enum Panel: String, Decodable {
        case none, closed, open
    }

    /// How many pages wait, and whether one asks the reader.
    struct Pages: Decodable, Equatable {
        let count: Int
        let attention: Bool
    }

    /// A line of the bar's menu: an action, or one of a group to choose from.
    struct MenuItem: Decodable, Equatable {
        let id: String
        let label: String
        let group: String?
        let checked: Bool?
    }

    /// The area the page is in: settings, usage or devices light their
    /// buttons.
    let area: String
    /// The projects' list shows: its button is lit, and a tap hides it.
    let projects: Bool
    let panel: Panel
    /// The agent's pages waiting in the closed panel, on its button, where
    /// the page shows no small window for them.
    let pages: Pages?
    let back: Bool
    let forward: Bool
    /// An update waits: the menu's button has the dot.
    let update: Bool
    /// The page's theme is dark.
    let dark: Bool
    let menu: [MenuItem]

    private static let maxJSON = 8 << 10
    private static let maxMenu = 16
    private static let maxText = 80
    private static let maxPages = 999

    /// Read from the page's JSON; nil past its bounds.
    init?(json: String) {
        guard json.utf8.count <= Self.maxJSON,
              let state = try? JSONDecoder().decode(BarState.self, from: Data(json.utf8)),
              state.area.count <= Self.maxText, state.menu.count <= Self.maxMenu,
              (0...Self.maxPages).contains(state.pages?.count ?? 0),
              state.menu.allSatisfy({ $0.id.count <= Self.maxText && $0.label.count <= Self.maxText
                  && ($0.group?.count ?? 0) <= Self.maxText })
        else { return nil }
        self = state
    }
}

/// BarTap is a tap on the vertical bar, as the page hears it.
enum BarTap: Equatable {
    case area(String)
    case panel, back, forward
    case menu(String)

    var json: String {
        let body: [String: String] = switch self {
        case let .area(area): ["kind": "bar", "do": "area", "area": area]
        case .panel: ["kind": "bar", "do": "panel"]
        case .back: ["kind": "bar", "do": "back"]
        case .forward: ["kind": "bar", "do": "forward"]
        case let .menu(item): ["kind": "bar", "do": "menu", "item": item]
        }
        let data = (try? JSONSerialization.data(withJSONObject: body, options: [.sortedKeys])) ?? Data()
        return String(data: data, encoding: .utf8) ?? ""
    }

    /// The message telling the page where the bar is: "leading",
    /// "trailing", or "none".
    static func edge(_ edge: String) -> String {
        #"{"edge":"\#(edge)","kind":"verticalBar"}"#
    }
}
