import SwiftUI
import UIKit

/// The bar of ShellBar.swift over an app with nothing in it, as a page is
/// presented over the full screen (the pairing scanner, which a simulator does
/// not have) and as the app gets another root. test-shell-bar.py runs it.
@main
struct ShellBarCheck: App {
    var body: some Scene {
        // Not the view's own task: that is cancelled as the page covers it.
        WindowGroup { Color.white.ignoresSafeArea().onAppear { if !begun { begun = true; Task { await check() } } } }
    }
}

/// What the bar tells the app: it says its edge once each time it is laid.
@MainActor private var told: [String] = []
@MainActor private var held = true
@MainActor private var begun = false

@MainActor
private func expect(_ holds: Bool, _ what: String) {
    print("\(holds ? "PASS" : "FAIL") \(what)")
    held = held && holds
}

@available(iOS 27.1, *)
@MainActor
private func bars() -> [UIWindow] {
    UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.flatMap(\.windows)
        .filter { $0.rootViewController != nil && String(describing: type(of: $0)).contains("BarWindow") }
}

@MainActor
private func check() async {
    guard #available(iOS 27.1, *) else { return done("no such bar before iOS 27.1") }
    let pause = { (seconds: Double) in try? await Task.sleep(for: .seconds(seconds)) }
    guard vandraShellBarStart({ text in
        let event = text.map { String(cString: $0) } ?? ""
        MainActor.assumeIsolated { told.append(event) }
    }), let state = try? String(contentsOfFile: CommandLine.arguments[1], encoding: .utf8),
        state.withCString({ vandraShellBarShow($0) })
    else { return done("the bar did not start") }
    await pause(3)
    let window = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.flatMap(\.windows).first(where: \.isKeyWindow)
    guard let window, let root = window.rootViewController, let bar = bars().first, !bar.isHidden else {
        return done("no bar is shown on this phone: \(told)")
    }
    let edges = { told.filter { $0.contains("\"edge\"") }.count }
    expect(bars().count == 1 && edges() == 1, "one bar is laid: \(told)")

    let page = UIViewController()
    page.modalPresentationStyle = .fullScreen
    // Not animated: nothing here waits for a screen to be drawn.
    root.present(page, animated: false)
    await pause(3)
    expect(root.presentedViewController === page && root.view.window == nil, "a page is over the full screen, and the app's view out of its window")
    expect(bars() == [bar] && edges() == 1, "it is the same bar, laid once: \(edges())")
    expect(bar.isHidden, "and away while the page is there")
    page.dismiss(animated: false)
    await pause(3)
    expect(root.presentedViewController == nil && root.view.window === window, "the page is gone, and the app's view in its window")
    expect(bars() == [bar] && edges() == 1, "it is still the same bar, laid once: \(edges())")
    expect(!bar.isHidden, "and there again")

    // Another root is another app to lay it over.
    window.rootViewController = UIViewController()
    await pause(3)
    expect(bars().count == 1 && bars() != [bar] && edges() == 2, "another root has a bar of its own, laid once: \(edges())")
    done(nil)
}

@MainActor
private func done(_ why: String?) {
    if let why { expect(false, why) }
    print("The bar's place \(held ? "passed" : "FAILED")")
    exit(held ? 0 : 1)
}
