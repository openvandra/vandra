/// Edge changes are deduplicated; a newly listening page always gets a snapshot.
struct BarEdgeNotice {
    private var last: String?

    mutating func message(edge: String, requested: Bool = false) -> String? {
        guard requested || edge != last else { return nil }
        last = edge
        return BarTap.edge(edge)
    }
}
