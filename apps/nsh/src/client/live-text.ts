import type { Item } from "@vandra/app";

// Each mounted reader keeps its own cursor. The authoritative item stays
// available for copy, reconciliation and readers that mount mid-stream.
const buffers = new WeakMap<object, LiveText>();

export class LiveText {
  #pieces: string[] = [];
  #listeners = new Set<() => void>();
  #full: string | undefined;

  get cursor() {
    return this.#pieces.length;
  }

  since(cursor: number) {
    return this.#pieces.slice(cursor).join("");
  }

  tail() {
    const parts: string[] = [];
    let left = 4096;
    for (let i = this.cursor - 1; i >= 0 && left > 0; i--) {
      const part = this.#pieces[i].slice(-left);
      left -= part.length;
      parts.push(part);
    }
    const tail = parts.reverse().join("").split("\n").slice(-32).join("\n");
    return (tail.charCodeAt(0) & 0xfc00) === 0xdc00 ? tail.slice(1) : tail;
  }

  full() {
    this.#full ??= this.#pieces.join("");
    return this.#full;
  }

  append(text: string) {
    if (!text) return;
    this.#full = undefined;
    this.#pieces.push(text);
  }

  subscribe(listener: () => void) {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  }

  notify() {
    for (const listener of this.#listeners) listener();
  }
}

export function liveText(value?: object) {
  return value && buffers.get(value);
}

// Only live values have a mutable tail. A new whole (even for the same id)
// gets its own buffer. Durable records never pass through here.
export function captureText(item: Item, dirty: Set<LiveText>) {
  const k = item.kind;
  const key =
    k.case === "agent" || k.case === "reasoning"
      ? "text"
      : k.case === "toolResult" && k.value.running
        ? "output"
        : undefined;
  if (!key || !k.value) return;
  const buffer = new LiveText();
  buffer.append(Reflect.get(k.value, key));
  buffers.set(k.value, buffer);
  Object.defineProperty(k.value, key, { enumerable: true, get: () => buffer.full() });
  return (delta: string) => {
    buffer.append(delta);
    dirty.add(buffer);
  };
}
