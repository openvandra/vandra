import UIKit

typealias BarHeard = @convention(c) (UnsafePointer<CChar>?) -> Void

/// The workspace's buttons in the system's vertical bar, on a phone that has
/// one (the iPhone Duo's end column): rarely used ones at the top, under the
/// time; those the thumb reaches for at the foot. As in the web app's iOS shell.
///
/// The system gives the bar only to a navigation controller, and the app's own
/// root is not in one, so a clear one is laid over it that takes no touch but
/// those on its bar. It has a window of its own: the app's sheets and dialogs
/// are presented over all of the app's, and the bar stays beside them.
@available(iOS 27.1, *)
@MainActor
private final class ShellBar: UIViewController {
    static var current: ShellBar?
    /// What the buttons show; none, and the bar is away. The app may say it
    /// before there is a window to lay the bar over.
    static var shows: BarShows? {
        didSet {
            current?.fill()
            current?.settle()
        }
    }

    private static var heard: BarHeard?

    private let over: BarWindow
    /// The app's own root: the bar's side is asked of it, for it is always shown.
    private weak var app: UIViewController?
    /// The app's window, held for itself: a page presented over the full screen
    /// takes the root's view out of it.
    private weak var window: UIWindow?
    private var traits: (any UITraitChangeRegistration)?
    /// Looks after the app while the phone has a bar in this shape.
    private var watch: CFRunLoopObserver?
    /// The system has a picker, a share sheet or an alert over the app.
    private var covered = false
    private let page = UIViewController()
    private lazy var navigation = UINavigationController(rootViewController: page)
    private var toldEdge: String?
    private var toldFoot: CGFloat?
    /// The keyboard covers the page, and the bar is away until it has gone.
    private var typing = false
    /// Where the keyboard is or is going, on the screen; nil once it has gone.
    private var keyboard: CGRect?
    /// Lower than any keyboard to type on, and higher than the row of shortcuts
    /// that is all there is of one with a hardware keyboard.
    private static let keysHeight: CGFloat = 120

    private let more = UIBarButtonItem(image: BarIcons.image("more"))
    private lazy var settings = button("settings")
    private lazy var usage = button("usage")
    private lazy var network = button("network")
    private lazy var panel = button("panel")
    private lazy var back = button("back")
    private lazy var forward = button("forward")
    private lazy var projects = button("projects")

    init(over app: UIViewController, of window: UIWindow, in scene: UIWindowScene) {
        self.app = app
        self.window = window
        over = BarWindow(windowScene: scene)
        super.init(nibName: nil, bundle: nil)
        over.backgroundColor = .clear
        over.windowLevel = .normal + 1
        over.rootViewController = self
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) { fatalError() }

    /// Tells heard of the bar from now on. It is laid over the app's root once
    /// there is one, and over another as the app's window or scene changes.
    static func start(_ heard: @escaping BarHeard) {
        let first = self.heard == nil
        self.heard = heard
        if first {
            for name in [UIWindow.didBecomeKeyNotification, UIScene.didActivateNotification, UIScene.didDisconnectNotification] {
                NotificationCenter.default.addObserver(forName: name, object: nil, queue: .main) { _ in
                    MainActor.assumeIsolated {
                        lay()
                        if name == UIScene.didActivateNotification { current?.returned() }
                    }
                }
            }
        }
        current?.toldEdge = nil
        current?.toldFoot = nil
        lay()
        current?.settle()
    }

    private static func lay() {
        guard current?.stands != true else { return }
        let (keyboard, typing) = (current?.keyboard, current?.typing ?? false)
        current?.leave()
        current = nil
        let scenes = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.filter { $0.activationState != .unattached }
        // An alert's window, or a menu's, is over the app's and not it.
        let window = scenes.flatMap(\.windows).first { $0.isKeyWindow && $0.windowLevel == .normal && $0.rootViewController != nil }
        guard let window, let scene = window.windowScene, let root = window.rootViewController else { return }
        let bar = ShellBar(over: root, of: window, in: scene)
        (bar.keyboard, bar.typing) = (keyboard, typing)
        current = bar
        bar.traits = root.registerForTraitChanges(UITraitCollection.systemTraitsAffectingVerticalBarEdge) { [weak bar] (_: UIViewController, _) in bar?.settle() }
        // Asked for now, for it to know the keyboard by the time it is read.
        _ = root.view.keyboardLayoutGuide
        bar.fill()
        bar.settle()
    }

    /// The app it was laid over is still its window's, whatever is over it.
    private var stands: Bool {
        guard let app, let window, let scene = window.windowScene else { return false }
        return window.rootViewController === app && !window.isHidden && scene === over.windowScene && scene.activationState != .unattached
    }

    /// Lets go of all it had: its window holds it, and the system its observers.
    private func leave() {
        watching(false)
        if let traits { app?.unregisterForTraitChanges(traits) }
        over.isHidden = true
        over.rootViewController = nil
    }

    /// Follows the keyboard and the app, on a phone with a bar in this shape;
    /// on another nothing is watched.
    private func watching(_ on: Bool) {
        guard on != (watch != nil) else { return }
        let center = NotificationCenter.default
        guard on else {
            if let watch { CFRunLoopObserverInvalidate(watch) }
            watch = nil
            center.removeObserver(self)
            (keyboard, typing) = (nil, false)
            return
        }
        center.addObserver(self, selector: #selector(keyboardMoves), name: UIResponder.keyboardWillChangeFrameNotification, object: nil)
        center.addObserver(self, selector: #selector(keyboardGone), name: UIResponder.keyboardDidHideNotification, object: nil)
        // Nothing says that something was presented, or that the app has another
        // root: looked at as the app has done its work, before the screen is drawn.
        watch = CFRunLoopObserverCreateWithHandler(nil, CFRunLoopActivity.beforeWaiting.rawValue, true, 0) { [weak self] _, _ in
            MainActor.assumeIsolated { self?.look() }
        }
        CFRunLoopAddObserver(CFRunLoopGetMain(), watch, .commonModes)
    }

    /// The app's own sheets and dialogs are over the full screen; what is
    /// presented in another way is the system's, and has the screen to itself.
    private func look() {
        guard stands else { return ShellBar.lay() }
        var shown = app?.presentedViewController, system = false
        while let one = shown {
            if one.modalPresentationStyle != .overFullScreen || one is UIAlertController { system = true }
            shown = one.presentedViewController
        }
        guard system != covered else { return }
        covered = system
        settle()
    }

    override func loadView() {
        let through = Through()
        through.page = { [weak self] in self?.page.viewIfLoaded }
        view = through
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        navigation.setNavigationBarHidden(true, animated: false)
        navigation.setToolbarHidden(true, animated: false)
        addChild(navigation)
        navigation.view.frame = view.bounds
        navigation.view.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(navigation.view)
        navigation.didMove(toParent: self)
        for clear in [view!, navigation.view!, page.view!] {
            clear.backgroundColor = .clear
            clear.isOpaque = false
        }
        page.toolbarItems = items()
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        settle()
    }

    /// The side of the screen the system's bar is on; "none" where the phone
    /// has none, or not in this shape.
    private var edge: String {
        switch app?.traitCollection.verticalBarEdge {
        case .leading: "leading"
        case .trailing: "trailing"
        default: "none"
        }
    }

    private func settle() {
        let edge = edge
        if edge != toldEdge {
            toldEdge = edge
            tell(["edge": edge])
        }
        watching(edge != "none")
        let shown = ShellBar.shows != nil && edge != "none" && !covered
        if over.isHidden == shown { over.isHidden = !shown }
        if navigation.isToolbarHidden != (!shown || typing) { navigation.setToolbarHidden(!shown || typing, animated: false) }
        // The bar lays out after the view: measured once it has.
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { [weak self] in self?.tellFoot() }
    }

    private func fill() {
        guard let shows = ShellBar.shows else { return }
        let names = shows.names
        for (item, name) in [
            (more, names.more), (settings, names.settings), (usage, names.usage), (network, names.network),
            (panel, names.panel), (back, names.back), (forward, names.forward), (projects, names.projects),
        ] where item.title != name { item.title = name }
        settings.isSelected = shows.area == "settings"
        usage.isSelected = shows.area == "usage"
        network.isSelected = shows.area == "devices"
        projects.isSelected = shows.projects
        panel.isEnabled = shows.panel != .none
        panel.isSelected = shows.panel == .open
        back.isEnabled = shows.back
        forward.isEnabled = shows.forward
        more.menu = menu(shows.menu)
        // The bar's glass follows the app's theme, not only the phone's.
        over.overrideUserInterfaceStyle = switch shows.scheme {
        case .system: .unspecified
        case .light: .light
        case .dark: .dark
        }
    }

    /// How far over the screen's foot the bar's last capsule ends, for the
    /// composer to end there too. The capsule is as wide as the bar's region
    /// and round its button, as far past it below as at its sides.
    private func tellFoot() {
        guard #available(iOS 27.2, *), !over.isHidden, !typing else { return }
        let area: UIView = page.view, region = area.edgeInsets(for: .bar(onEdge: edge == "leading" ? .left : .right))
        guard let button = projects.frame(in: area), !button.isEmpty else { return }
        let width = area.bounds.width - region.left - region.right
        guard width >= button.width else { return }
        let foot = max(0, area.bounds.height - button.maxY - (width - button.width) / 2).rounded()
        guard foot != toldFoot else { return }
        toldFoot = foot
        tell(["foot": Double(foot)])
    }

    private func tell(_ event: [String: Any]) {
        guard let bytes = try? JSONSerialization.data(withJSONObject: event), let text = String(data: bytes, encoding: .utf8) else { return }
        text.withCString { ShellBar.heard?($0) }
    }

    /// A touch on the bar, with the turn of the bar it was on: the app may have
    /// taken that one away since.
    private func act(_ event: [String: Any]) {
        guard let turn = ShellBar.shows?.turn else { return }
        tell(event.merging(["turn": turn]) { $1 })
    }

    /// Away as the keyboard comes, and back once it has gone. Its going is not
    /// always told as its being gone, so it is looked at after the time it takes.
    @objc private func keyboardMoves(_ note: Notification) {
        guard let end = note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? CGRect else { return }
        keyboard = end
        if covers { return typed(true) }
        let takes = note.userInfo?[UIResponder.keyboardAnimationDurationUserInfoKey] as? Double ?? 0
        DispatchQueue.main.asyncAfter(deadline: .now() + takes + 0.05) { [weak self] in
            guard let self else { return }
            typed(covers)
        }
    }

    @objc private func keyboardGone() {
        keyboard = nil
        typed(false)
    }

    /// Back in the app: a keyboard that went meanwhile may not have been told.
    /// The app's own guide says where it is, once the app is laid out again.
    private func returned() {
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.6) { [weak self] in
            guard let self, typing, let page = app?.viewIfLoaded else { return }
            page.layoutIfNeeded()
            if page.keyboardLayoutGuide.layoutFrame.height < ShellBar.keysHeight { keyboardGone() }
        }
    }

    private var covers: Bool {
        guard let keyboard, let screen = over.windowScene?.screen else { return false }
        let part = view.convert(keyboard, from: screen.coordinateSpace).intersection(view.bounds)
        return !part.isNull && part.width > 0 && part.height >= ShellBar.keysHeight
    }

    private func typed(_ now: Bool) {
        guard now != typing else { return }
        typing = now
        settle()
    }

    /// Grouped in capsules by the spaces between them.
    private func items() -> [UIBarButtonItem] {
        let items = [
            more, settings, .flexibleSpace(),
            usage, network, .fixedSpace(8),
            panel, .fixedSpace(8),
            back, forward, .fixedSpace(8),
            projects,
        ]
        // Where the bar is short (the outer screen on its side), the system
        // folds the rarely used into its own menu first, the thumb's last.
        for item in [more, settings, usage, network] { item.visibilityPriority = .low }
        for item in [back, projects] { item.visibilityPriority = .high }
        for item in items {
            item.axisBehavior = .verticalPreferred
            // Lit in the text's colour, as the app's own buttons are.
            item.tintColor = .label
        }
        return items
    }

    private func button(_ name: String) -> UIBarButtonItem {
        UIBarButtonItem(image: BarIcons.image(name), primaryAction: UIAction { [weak self] _ in self?.act(["tap": name]) })
    }

    /// The menu's lines in order, those of a group a choice among them.
    private func menu(_ lines: [BarShows.Line]) -> UIMenu {
        var children: [UIMenuElement] = [], index = 0
        while index < lines.count {
            guard let group = lines[index].group else {
                children.append(action(lines[index]))
                index += 1
                continue
            }
            let members = lines[index...].prefix { $0.group == group }
            children.append(UIMenu(options: [.displayInline, .singleSelection], children: members.map(action)))
            index += members.count
        }
        return UIMenu(children: children)
    }

    private func action(_ line: BarShows.Line) -> UIAction {
        UIAction(title: line.label, state: line.checked == true ? .on : .off) { [weak self] _ in self?.act(["menu": line.id]) }
    }

    /// Takes only what is on the bar: a touch on the clear page, or on what
    /// holds it, is for the app under it.
    private final class Through: UIView {
        var page: () -> UIView? = { nil }
        override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
            guard let hit = super.hitTest(point, with: event), hit !== self, let page = page() else { return nil }
            return hit.isDescendant(of: page) || page.isDescendant(of: hit) ? nil : hit
        }
    }
}

/// The bar's window: a touch beside the bar is for the app's, and the keyboard
/// stays with the app's as the bar is touched.
@available(iOS 27.1, *)
private final class BarWindow: UIWindow {
    override var canBecomeKey: Bool { false }

    override func hitTest(_ point: CGPoint, with event: UIEvent?) -> UIView? {
        guard let hit = super.hitTest(point, with: event), let root = rootViewController?.viewIfLoaded else { return nil }
        // What holds the clear page is not a place to touch; a menu the bar
        // opens is in this window too, beside the page.
        return hit !== root && root.isDescendant(of: hit) ? nil : hit
    }
}

/// False where the system has no such bar for any phone.
@_cdecl("vandra_shell_bar_start")
func vandraShellBarStart(_ heard: @escaping BarHeard) -> Bool {
    guard #available(iOS 27.1, *) else { return false }
    DispatchQueue.main.async { ShellBar.start(heard) }
    return true
}

/// False for a state it cannot read. The bar goes away then too: the app has
/// buttons of its own where it has no bar.
@_cdecl("vandra_shell_bar_show")
func vandraShellBarShow(_ state: UnsafePointer<CChar>) -> Bool {
    guard #available(iOS 27.1, *) else { return true }
    let shows: BarShows?, read: Bool
    do { (shows, read) = (try BarShows.read(String(cString: state)), true) } catch { (shows, read) = (nil, false) }
    DispatchQueue.main.async { ShellBar.shows = shows }
    return read
}
