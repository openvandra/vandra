import AppKit
import UserNotifications

/// Notifier shows the web client's notices as the system's, and opens the
/// conversation one is about when it is clicked.
final class Notifier: NSObject, UNUserNotificationCenterDelegate {
    /// Opens a route of the web client, such as "#/c/<id>".
    var open: ((String) -> Void)?

    #if AUTOMATION
    /// What was posted, for tests, which post nothing to the system.
    static var posted: [[String: String]] = []
    #endif

    override init() {
        super.init()
        #if !AUTOMATION
        UNUserNotificationCenter.current().delegate = self
        #endif
    }

    /// post shows a notice, replacing an earlier one about the same target.
    func post(title: String, body: String, target: String) {
        #if AUTOMATION
        Notifier.posted.append(["title": title, "body": body, "target": target])
        #else
        let center = UNUserNotificationCenter.current()
        center.requestAuthorization(options: [.alert, .sound]) { granted, _ in
            guard granted else { return }
            let content = UNMutableNotificationContent()
            content.title = title
            content.body = body
            content.sound = .default
            content.userInfo = ["target": target]
            center.add(UNNotificationRequest(identifier: target, content: content, trigger: nil))
        }
        #endif
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
        withCompletionHandler done: @escaping () -> Void
    ) {
        if let target = response.notification.request.content.userInfo["target"] as? String {
            DispatchQueue.main.async { self.open?(target) }
        }
        done()
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification,
        withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        // The web client asks only when the reader is not looking.
        done([.banner, .sound])
    }
}
