import UIKit

/// WindowControls is where an iPad window's own buttons (close, minimise,
/// full screen, at its top left) leave the page room.
enum WindowControls {
    /// How far past the page's start they reach, 0 without them: with
    /// them, the safe area rounded about the corners is wider at the left
    /// than at the right, where only the corner rounds it.
    static func inset(safe: UIEdgeInsets, cornered: UIEdgeInsets) -> CGFloat {
        cornered.left > cornered.right ? max(0, cornered.left - safe.left) : 0
    }
}
