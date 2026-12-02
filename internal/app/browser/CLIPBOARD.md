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
Images and rich clipboard formats are not synchronized.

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
