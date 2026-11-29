// Held keeps copies in the page's memory by key, the latest used last,
// within maxCount copies and maxBytes in all: what was shown shows again
// at once, without waiting on storage or a Node.
export class Held<T> {
  readonly #copies = new Map<string, { value: T; bytes: number }>();
  #bytes = 0;

  constructor(
    readonly maxCount: number,
    readonly maxBytes: number,
    readonly sizeOf: (value: T) => number,
  ) {}

  get(key: string): T | undefined {
    const c = this.#copies.get(key);
    if (!c) return undefined;
    // Used again, it is the latest.
    this.#copies.delete(key);
    this.#copies.set(key, c);
    return c.value;
  }

  // set holds value as key; one larger than maxBytes is not held at all.
  set(key: string, value: T): void {
    this.delete(key);
    const bytes = this.sizeOf(value);
    if (bytes > this.maxBytes) return;
    this.#copies.set(key, { value, bytes });
    this.#bytes += bytes;
    for (const [k, c] of this.#copies) {
      if (this.#copies.size <= this.maxCount && this.#bytes <= this.maxBytes) break;
      this.#copies.delete(k);
      this.#bytes -= c.bytes;
    }
  }

  delete(key: string): void {
    const c = this.#copies.get(key);
    if (!c) return;
    this.#copies.delete(key);
    this.#bytes -= c.bytes;
  }

  clear(): void {
    this.#copies.clear();
    this.#bytes = 0;
  }
}
