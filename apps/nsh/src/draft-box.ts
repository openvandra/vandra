import type { ComposerPart } from "agentui/native";
import { cleanup, effect, Storage, signal } from "nsh";
import { type DraftStorage, Drafts } from "./client/drafts.ts";
import type { Attached } from "./client/files.ts";
import type { ComposerFiles } from "./composer-files.ts";
import { mergeDraftWithFiles } from "./local-sends.ts";

// Index only keys, including drafts loaded before a box has opened.
// Drafts owns the bounded values, attachments, versions and persistence.
export class NodeDrafts extends Drafts {
  #roster?: { network: string; nodes: ReadonlySet<string> };
  #keys = new Set<string>();
  constructor(storage?: DraftStorage) {
    super(
      storage && {
        read: async () => {
          const raw = await storage.read();
          if (raw && raw.length <= 256 * 1024) {
            const rows: unknown = JSON.parse(raw);
            if (Array.isArray(rows)) {
              for (const row of rows) if (typeof row?.key === "string") this.#keys.add(row.key);
            }
          }
          return raw;
        },
        write: (value) => storage.write(value),
      },
    );
    void this.loaded.then(() => {
      this.#trim();
      if (this.#roster) this.prune(this.#roster.network, this.#roster.nodes);
    });
  }
  #trim() {
    for (const key of this.#keys) if (!this.take(key)) this.#keys.delete(key);
  }
  override keep(key: string, parts: ComposerPart[], files: ReadonlyMap<string, Attached>) {
    super.keep(key, parts, files);
    this.#keys.add(key);
    if (this.#keys.size > 64) this.#trim();
  }
  prune(network: string, nodes: ReadonlySet<string>) {
    this.#roster = { network, nodes };
    for (const key of this.#keys) {
      const [owner, node, name] = key.split("/", 3);
      // A Network's unassigned new draft has no Node component.
      if (owner !== network || name === undefined || nodes.has(node)) continue;
      this.#keys.delete(key);
      this.sending(key)();
    }
  }
}

// storedDrafts are a saved Network's, kept on this device.
export function storedDrafts(account: string) {
  const key = `native-drafts:${account}`;
  return new NodeDrafts({
    read: () => Storage.getItem(key),
    write: (value) => Storage.setItem(key, value),
  });
}

// A failed send can outlive the box that submitted it. Notify the box
// displaying the origin now, including one mounted after a round trip.
const boxes = new WeakMap<Drafts, Set<(key: string) => void>>();

export function recoverDraft(
  drafts: Drafts,
  key: string,
  parts: ComposerPart[],
  attachments: ReadonlyMap<string, Attached> = new Map(),
) {
  if (!parts.length) return;
  const latest = drafts.take(key);
  const merged = mergeDraftWithFiles(
    parts,
    attachments,
    latest?.value ?? [],
    latest?.files ?? new Map(),
  );
  drafts.keep(key, merged.parts, merged.files);
  for (const refresh of boxes.get(drafts) ?? []) refresh(key);
}

// draftBox is what a message box holds, kept under its key while the box is away.
export function draftBox(options: {
  drafts: Drafts;
  files: ComposerFiles;
  // network is the id of the Network the box writes to: another one paired in
  // the same place never shows its drafts.
  network: () => string;
  key: () => string;
  // paused is while the box holds something other than its draft.
  paused?: () => boolean;
}) {
  const { drafts, files } = options;
  const value = signal<ComposerPart[]>([]);
  let shown = value();
  // The key whose draft is known to be empty: as kept, whatever runs first.
  const emptied = signal("");
  let at: string | undefined;
  const show = () => {
    const kept = drafts.take(at!);
    files.restore(kept?.files);
    shown = kept?.value ?? [];
    value.set(shown);
  };
  effect(() => {
    const key = `${options.network()}/${options.key()}`;
    const current = value();
    const paused = options.paused?.() ?? false;
    if (key !== at) {
      at = key;
      show();
    } else if (!paused && current !== shown) {
      shown = current;
      drafts.keep(key, current, files.held());
    }
    if (!paused) emptied.set(drafts.take(key) ? "" : key);
  });
  const listeners = boxes.get(drafts) ?? new Set<(key: string) => void>();
  boxes.set(drafts, listeners);
  // A late recovery can replace a focused native editor's entire document.
  // Start a fresh editing session so its next keystroke cannot replay a
  // fragment of the old text into the merged draft.
  const recovery = signal(0);
  let revision = 0;
  const refresh = (key: string) => {
    if (at !== key || options.paused?.()) return;
    show();
    recovery.set(++revision);
  };
  listeners.add(refresh);
  let disposed = false;
  cleanup(() => {
    disposed = true;
    listeners.delete(refresh);
  });
  void drafts.loaded.then(() => {
    if (!disposed && !options.paused?.() && !value().length) show();
  });
  cleanup(
    drafts.watch((key) => {
      if (key !== at || options.paused?.()) return;
      files.clear();
      shown = [];
      value.set(shown);
    }),
  );
  return {
    value,
    recovery,
    // empty says whether nothing is written in the box of its key now.
    empty: () => emptied() === `${options.network()}/${options.key()}`,
    // restore puts the draft back, after the box held something else.
    restore: show,
    // sending is called as the box's message goes out; what it returns, once it
    // was delivered, empties the box unless it was written in since.
    sending: () => drafts.sending(at!),
  };
}
