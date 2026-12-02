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
document. Unknown focus uses native text insertion.

Custom copy/cut handlers are observed through document-local DataTransfer
hooks. A handler can bypass those hooks with methods from another realm.
When a cancelled event has no observed write, the selected text is used if
nonempty; otherwise there is no result. This can return the selection rather
than the handler's custom text, but does not accidentally clear the viewer's
clipboard. An observed explicit empty write or clear remains supported.
Images and rich clipboard formats are not synchronized.
