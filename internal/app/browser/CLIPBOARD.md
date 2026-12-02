# Remote clipboard

The Node accepts a clipboard result only while serving a viewer's copy/cut
key or copy-menu request. It relays a native editing command and pulls one
result from the focused document, within a one-second deadline. Results go
only to the requesting viewer. Page scripts cannot push clipboard content
through DOM events, and ordinary agent key dispatch does not open a window.

Each document keeps its own virtual plain-text clipboard. Script writes
update that value but do not reach viewers outside a Node-owned gesture.
Focused iframe documents, including out-of-process frames and closed-shadow
iframe owners, are resolved through CDP. Paste validates the authorized
isolated-world DOM object and delivers in the same evaluation. Navigation
invalidates the object; delivery is dropped rather than retried in a new
document. Unresolved focus drops the paste; confirmed frame focus uses native text insertion.

Custom copy/cut handlers are observed through document-local DataTransfer
hooks. A handler can bypass those hooks with methods from another realm.
When a cancelled event has no observed write, the selected text is used if
nonempty; otherwise there is no result. This can return the selection rather
than the handler's custom text, but does not accidentally clear the viewer's
clipboard. An observed explicit empty write or clear remains supported.

Rich formats (text/html, image/png) come from the browser's own clipboard,
which headless Chrome keeps in memory, apart from the machine's. The capture
extension's page, focused by CDP emulation, reads it. A copy holds it for the
whole browser, marks it with a nonce before the key, and after the gesture
reads it once, each format within its limit (text 1 MiB, HTML 4 MiB, PNG
8 MiB). It clears it as it lets it go, whatever the copy came to; a page's
later write is replaced by the next copy's mark. Paste shortcuts never reach
the browser: a paste is a clipboard input only. Its formats go with the result only if its plain text
is exactly the text the document gave; otherwise the result is plain text.
Without a streamed page, where the extension page is not open, copies are
plain text. The Node keeps one copy's formats per viewer for a minute; only
that viewer's device reads them, by "browser.clipboard", while it stays
viewing in the same generation.

A paste carries the same formats, in bounded parts the Node assembles per
viewer. The authorized document receives them in its paste event's
DataTransfer, the image as a File. Without cancellation, an editable element
holding the selection gets the nodes the Sanitizer API leaves of the HTML,
inserted at the selection, never parsed again as markup; otherwise, or where
that API is missing, it gets the plain text. A focused frame of another process
gets the plain text natively. Files other than PNG images are not carried.

The main-world clipboard hook is writable by its page. A page can replace
its begin/take methods and choose the text returned during the next viewer
gesture, just as a copy handler can choose custom text. This does not grant
a publication window or access to another origin: the Node pulls once from
the targeted document object, rejects missing or malformed text, and enforces
the 1 MiB limit. Copy and paste transactions are serialized per page and use
separate CDP object groups. A paste whose authorized focus changes is dropped;
native insertion is used only when frame focus was identified before delivery.

For an initially focused iframe, the Node resolves focus again immediately
before native insertion and drops the paste if the frame owner changed.
There remains a race between that check and Input.insertText: navigation or
focus changes can redirect native input, as with a local keyboard paste.
Copy's one-second window includes waiting for the per-page clipboard lock;
canceled waiters leave immediately. CDP send waits are cancellable and have
one bounded writer per connection; transports use the request's write deadline.
Menu-copy results also require the original viewer to remain registered and
active in the same viewing generation when the result returns.
