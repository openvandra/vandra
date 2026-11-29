import UIKit

/// VerticalBar is the workspace's buttons in the system's vertical bar, on
/// a phone that has one (the iPhone Duo's end column): rarely used ones at
/// the top, under the time; those the thumb reaches for at the foot.
@available(iOS 27.1, *)
@MainActor
final class VerticalBar {
    private let tap: (BarTap) -> Void
    /// The pages the panel's badge last showed.
    private var shownPages: BarState.Pages?
    private let more = UIBarButtonItem(image: UIImage(named: "Bar/more"))
    private lazy var settings = button("settings", "Settings", .area("settings"))
    private lazy var usage = button("usage", "Usage", .area("usage"))
    private lazy var network = button("network", "Network", .area("devices"))
    private lazy var panel = button("panel", "Side panel", .panel)
    private lazy var back = button("back", "Back", .back)
    private lazy var forward = button("forward", "Forward", .forward)
    private lazy var projects = button("projects", "Projects", .area("projects"))

    init(tap: @escaping (BarTap) -> Void) {
        self.tap = tap
        // Named in the system's menu, where a short bar folds them.
        more.title = "More"
    }

    /// The bar's items, as the view controller's toolbar items: grouped in
    /// capsules by the spaces between them.
    lazy var items: [UIBarButtonItem] = {
        let items = [
            more, settings, .flexibleSpace(),
            usage, network, .fixedSpace(8),
            panel, .fixedSpace(8),
            back, forward, .fixedSpace(8),
            projects,
        ]
        // Where the bar is short (the cover screen on its side), the system
        // folds the rarely used into its own menu first, the thumb's last.
        for item in [more, settings, usage, network] { item.visibilityPriority = .low }
        for item in [back, projects] { item.visibilityPriority = .high }
        for item in items {
            item.axisBehavior = .verticalPreferred
            // The current area lit in the text's colour, as the page's own
            // buttons are, not the system's blue.
            item.tintColor = .label
        }
        return items
    }()

    /// How far above view's bottom the bar's last capsule ends, for the page
    /// to end its own last line there too; nil until the bar is laid out.
    @available(iOS 27.2, *)
    func footInset(in view: UIView, edge: UIRectEdge) -> CGFloat? {
        let region = view.edgeInsets(for: .bar(onEdge: edge))
        return Self.footInset(viewHeight: view.bounds.height, foot: projects.frame(in: view) ?? .zero,
                              barWidth: view.bounds.width - region.left - region.right)
    }

    /// The capsule is as wide as the bar's region and round its button, as
    /// far past it below as at its sides.
    static func footInset(viewHeight: CGFloat, foot: CGRect, barWidth: CGFloat) -> CGFloat? {
        guard !foot.isEmpty, barWidth >= foot.width else { return nil }
        return max(0, viewHeight - foot.maxY - (barWidth - foot.width) / 2)
    }

    /// show sets the buttons as state says; true where a badge changed,
    /// which the bar draws only as its items are given again.
    @discardableResult
    func show(_ state: BarState) -> Bool {
        let areas = ["settings": settings, "usage": usage, "devices": network]
        for (area, item) in areas { item.isSelected = state.area == area }
        projects.isSelected = state.projects
        panel.isEnabled = state.panel != .none
        panel.isSelected = state.panel == .open
        let pages = (state.pages?.count ?? 0) > 0 ? state.pages : nil
        let badged = pages != shownPages
        shownPages = pages
        panel.badge = Self.badge(pages)
        back.isEnabled = state.back
        forward.isEnabled = state.forward
        more.image = state.update ? Self.withDot(UIImage(named: "Bar/more"), dark: state.dark) : UIImage(named: "Bar/more")
        more.menu = menu(state.menu)
        return badged
    }

    /// The agent's pages on the panel's button: the system's count, quiet
    /// in its fill; the system's own badge where one asks the reader, as
    /// the page's small window calls it out.
    private static func badge(_ pages: BarState.Pages?) -> UIBarButtonItem.Badge? {
        guard let pages, pages.count > 0 else { return nil }
        var badge = UIBarButtonItem.Badge.count(pages.count)
        if !pages.attention {
            badge.backgroundColor = .tertiarySystemFill
            badge.foregroundColor = .label
        }
        return badge
    }

    /// The page's status dot on an icon, at its top end: the info tone's
    /// 8pt dot (the page's --info, Tailwind's blue-700, blue-400 dark),
    /// not the system's red badge.
    private static func withDot(_ icon: UIImage?, dark: Bool) -> UIImage? {
        guard let icon else { return nil }
        let traits = UITraitCollection(userInterfaceStyle: dark ? .dark : .light)
        let ink = UIColor.label.resolvedColor(with: traits)
        let dot = dark ? UIColor(red: 0x51 / 255, green: 0xA2 / 255, blue: 1, alpha: 1)
            : UIColor(red: 0x14 / 255, green: 0x47 / 255, blue: 0xE6 / 255, alpha: 1)
        let size = icon.size
        let image = UIGraphicsImageRenderer(size: size).image { _ in
            icon.withTintColor(ink).draw(at: .zero)
            dot.setFill()
            UIBezierPath(ovalIn: CGRect(x: size.width - 8, y: 0, width: 8, height: 8)).fill()
        }
        return image.withRenderingMode(.alwaysOriginal)
    }

    private func button(_ image: String, _ label: String, _ action: BarTap) -> UIBarButtonItem {
        let item = UIBarButtonItem(image: UIImage(named: "Bar/\(image)"),
                                   primaryAction: UIAction { [weak self] _ in self?.tap(action) })
        item.title = label
        return item
    }

    /// The menu's lines in order, those of a group a choice among them.
    private func menu(_ lines: [BarState.MenuItem]) -> UIMenu {
        var children: [UIMenuElement] = []
        var index = 0
        while index < lines.count {
            let line = lines[index]
            guard let group = line.group else {
                children.append(action(line))
                index += 1
                continue
            }
            let members = lines[index...].prefix { $0.group == group }
            children.append(UIMenu(options: [.displayInline, .singleSelection], children: members.map(action)))
            index += members.count
        }
        return UIMenu(children: children)
    }

    private func action(_ line: BarState.MenuItem) -> UIAction {
        let id = line.id
        return UIAction(title: line.label, state: line.checked == true ? .on : .off) { [weak self] _ in
            self?.tap(.menu(id))
        }
    }
}
