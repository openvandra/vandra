import CoreGraphics

/// TopRow is where the system puts a bar's row along the screen's top,
/// where that row lies inside the band the top safe area keeps (the
/// iPhone Duo open upright: beside the time and status, which take the
/// band's end). The page's own top row goes there, as the system's apps
/// put theirs, and the page past the band under it; elsewhere the bar's
/// row is under the safe area and the page starts at it.
struct TopRow: Equatable {
    /// From the screen's top, its start, its end.
    let top: CGFloat
    let height: CGFloat
    let start: CGFloat
    let end: CGFloat

    static func within(bar: CGRect, width: CGFloat, safeTop: CGFloat) -> TopRow? {
        guard !bar.isEmpty, bar.minY > 0, bar.maxY <= safeTop + 0.5 else { return nil }
        return TopRow(top: bar.minY, height: bar.height, start: bar.minX, end: max(0, width - bar.maxX))
    }
}
