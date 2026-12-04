import UIKit

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    private var server: WebServer?
    private var controller: WebViewController?
    /// ready is whether the page can be opened: the bundled server serves.
    private var ready = false
    /// A vandra:// link the app was opened with before the page could be.
    private var pending: URL?

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        guard let scene = scene as? UIWindowScene else { return }
        let controller = WebViewController()
        self.controller = controller
        let window = UIWindow(windowScene: scene)
        window.rootViewController = UINavigationController(rootViewController: controller)
        window.makeKeyAndVisible()
        self.window = window
        pending = options.urlContexts.first.flatMap { openRoute($0.url.absoluteString) }
        guard let root = Bundle.main.url(forResource: "web", withExtension: nil) else {
            controller.failed("The bundled web client is missing. Rebuild and reinstall Vandra.")
            return
        }
        let server = WebServer(root: root)
        self.server = server
        server.start(ready: { [weak self] in
            guard let self else { return }
            if !ready || pending != nil {
                controller.open(pending ?? LocalOrigin.url)
            } else {
                controller.reloadAfterServerRecovery()
            }
            ready = true
            pending = nil
        }, failed: { [weak self] message in
            self?.ready = false
            controller.failed(message)
        })
    }

    func sceneDidDisconnect(_ scene: UIScene) {
        server?.stop()
        ready = false
    }

    func sceneDidEnterBackground(_ scene: UIScene) {
        server?.suspend()
    }

    func sceneWillEnterForeground(_ scene: UIScene) {
        server?.checkServing()
    }

    /// Links opened with the app go to the page as they are; it reads them.
    func scene(_ scene: UIScene, openURLContexts contexts: Set<UIOpenURLContext>) {
        guard let page = contexts.first.flatMap({ openRoute($0.url.absoluteString) }) else { return }
        if ready { controller?.open(page) } else { pending = page }
    }
}
