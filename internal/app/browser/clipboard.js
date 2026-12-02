(() => {
  if (window.__vandraClipboard) return;
  const limit = 1 << 20;
  let text = "";
  let armed = null;
  let sequence = 0;
  const set = (value, publish = true) => {
    if (new TextEncoder().encode(value).length > limit)
      throw new DOMException("Clipboard text exceeds 1 MiB", "QuotaExceededError");
    text = value;
    if (publish && armed) armed.result = { text };
  };
  const selected = () => {
    const el = document.activeElement;
    return el instanceof HTMLInputElement || el instanceof HTMLTextAreaElement
      ? el.value.slice(el.selectionStart ?? 0, el.selectionEnd ?? 0)
      : String(getSelection() || "");
  };
  const events = new WeakMap();
  const writes = new WeakMap();
  const getData = DataTransfer.prototype.getData;
  // Native clipboard data expires after dispatch. Record successful writes
  // while it is accessible, even when a handler stops propagation.
  const track = (prototype, methods) => {
    for (const method of methods) {
      const native = prototype[method];
      prototype[method] = function (...args) {
        const result = Reflect.apply(native, this, args);
        const pending = writes.get(this);
        if (pending && pending.event.eventPhase !== 0) {
          pending.copied = Reflect.apply(getData, pending.data, ["text/plain"]);
          pending.written = true;
        }
        return result;
      };
    }
  };
  track(DataTransfer.prototype, ["setData", "clearData"]);
  track(DataTransferItemList.prototype, ["add", "remove", "clear"]);
  const capture = (event) => {
    const existing = events.get(event);
    if (existing) return existing;
    const pending = {
      event,
      data: event.clipboardData,
      items: event.clipboardData?.items,
      fallback: selected(),
      copied: "",
      written: false,
      gesture: event.isTrusted ? armed : null,
      finished: false,
    };
    events.set(event, pending);
    if (pending.data) {
      writes.set(pending.data, pending);
      writes.set(pending.items, pending);
    }
    if (pending.gesture) pending.gesture.event = pending;
    setTimeout(() => finish(pending));
    return pending;
  };
  const finish = (pending) => {
    if (pending.finished || pending.event.eventPhase !== 0) return;
    pending.finished = true;
    if (pending.data) {
      writes.delete(pending.data);
      writes.delete(pending.items);
    }
    const publish = pending.gesture !== null && pending.gesture === armed;
    try {
      if (pending.event.defaultPrevented && pending.written) set(pending.copied, publish);
      // A page can borrow native DataTransfer methods from another realm.
      // Without an observed write, keep the selection instead of clearing it.
      else if (pending.fallback && !(pending.event.defaultPrevented && publish && armed.result))
        set(pending.fallback, publish);
    } catch {}
  };
  for (const type of ["copy", "cut"]) window.addEventListener(type, capture, true);
  window.addEventListener(
    "paste",
    (event) => {
      const value = event.clipboardData?.getData("text/plain");
      if (typeof value === "string" && new TextEncoder().encode(value).length <= limit)
        text = value;
    },
    true,
  );
  const api = navigator.clipboard;
  if (api) {
    api.writeText = async (value) => set(String(value));
    api.readText = async () => text;
    api.write = async (items) => {
      const item = items.find((item) => item.types.includes("text/plain"));
      if (!item) throw new DOMException("Only plain text is supported", "NotSupportedError");
      set(await (await item.getType("text/plain")).text());
    };
    api.read = async () => [
      new ClipboardItem({ "text/plain": new Blob([text], { type: "text/plain" }) }),
    ];
  }
  window.__vandraClipboard = {
    begin: () => {
      armed = { id: ++sequence, result: null, event: null };
      return armed.id;
    },
    take: (id) => {
      if (!armed || armed.id !== id) return null;
      if (armed.event) finish(armed.event);
      const result = armed.result;
      armed = null;
      return result;
    },
  };
})();
