import ObjectiveC
import UIKit
import WebKit

/// FormAccessory takes WebKit's row over the keyboard (previous, next,
/// done) away from a web view. The page's fields are not a form to step
/// through, a tap beside a field already puts the keyboard away, and the
/// row, which WebKit does not count in the room the keyboard leaves the
/// page, covers what sits on the keyboard. WebKit has no setting for it:
/// its view that takes the keyboard's focus is given a subclass whose
/// accessory view is none. Where WebKit has no such view, the row stays.
enum FormAccessory {
    private static let plain: AnyClass? = {
        guard let content = NSClassFromString("WKContentView"),
              let accessory = class_getInstanceMethod(UIResponder.self, #selector(getter: UIResponder.inputAccessoryView)),
              let assistant = class_getInstanceMethod(UIResponder.self, #selector(getter: UIResponder.inputAssistantItem))
        else { return nil }
        let name = "VandraPlainContentView"
        guard let made = objc_allocateClassPair(content, name, 0) else { return NSClassFromString(name) }
        let none: @convention(block) (AnyObject) -> UIView? = { _ in nil }
        class_addMethod(made, #selector(getter: UIResponder.inputAccessoryView), imp_implementationWithBlock(none),
                        method_getTypeEncoding(accessory))
        // An iPad's shortcuts bar over the keyboard, which WebKit fills
        // with the same row's buttons as a field takes the focus.
        let empty: @convention(block) (AnyObject) -> UITextInputAssistantItem = { _ in EmptyAssistantItem.shared }
        class_addMethod(made, #selector(getter: UIResponder.inputAssistantItem), imp_implementationWithBlock(empty),
                        method_getTypeEncoding(assistant))
        objc_registerClassPair(made)
        return made
    }()

    static func hide(in web: WKWebView) {
        guard let plain, let content = NSClassFromString("WKContentView"),
              let view = web.scrollView.subviews.first(where: { type(of: $0) == content })
        else { return }
        object_setClass(view, plain)
    }
}

/// A shortcuts bar that keeps no buttons, whoever gives it some.
private final class EmptyAssistantItem: UITextInputAssistantItem {
    static let shared = EmptyAssistantItem()

    override var leadingBarButtonGroups: [UIBarButtonItemGroup] {
        get { [] }
        set {}
    }

    override var trailingBarButtonGroups: [UIBarButtonItemGroup] {
        get { [] }
        set {}
    }
}
