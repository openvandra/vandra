import CoreGraphics

/// KeyboardUp says whether the keyboard covers the view, from where UIKit
/// says it is going. Up as soon as it is to cover the view; down only once
/// it has gone and has not come back meanwhile: moving the focus from one
/// field to another hides and shows it again, the hide's end told last.
struct KeyboardUp {
    private(set) var up = false
    /// Where the keyboard was last said to end covers the view.
    private var covers = false

    /// The keyboard is to end at frame, in the view's coordinates; true
    /// if that raises it.
    mutating func moves(to frame: CGRect, over bounds: CGRect) -> Bool {
        let overlap = frame.intersection(bounds)
        covers = !overlap.isNull && overlap.height > 0 && overlap.width > 0
        guard covers, !up else { return false }
        up = true
        return true
    }

    /// A keyboard has gone; true if that puts it down.
    mutating func gone() -> Bool {
        guard up, !covers else { return false }
        up = false
        return true
    }
}
