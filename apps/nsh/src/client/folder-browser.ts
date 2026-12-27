import { Failure } from "@openvandra/keywire/state";
import type { Directories } from "@vandra/app";
import type { ViewerFile } from "agentui/native";
import { childPath, folderPath, parentOf } from "../../../web/src/sessions/folders.ts";
import { READ_TIMEOUT_MS, readWithin } from "./timeout.ts";

export type FolderWords = {
  notFound: string;
  invalid: string;
  /** With {error} for what the Node said. */
  failed: string;
  limit: string;
};
export type FolderBrowserState = {
  folder: ViewerFile;
  selected: string | null;
  hidden: boolean;
  loading: boolean;
  error: string;
  partial: boolean;
};
const MAX_LISTINGS = 32;

/**
 * A Node's folders as they are walked, to choose one: web's projectFolders,
 * without its React icon and its own choosing, which nsh's client does.
 */
export class FolderBrowser {
  state: FolderBrowserState = {
    folder: { id: "", name: "", directory: true },
    selected: null,
    hidden: false,
    loading: true,
    error: "",
    partial: false,
  };
  #revision = 0;
  #home = "";
  #listings = new Map<string, Directories>();
  #activeAbort?: AbortController;
  constructor(
    readonly list: (path: string, hidden: boolean, signal?: AbortSignal) => Promise<Directories>,
    readonly changed: (state: FolderBrowserState) => void,
    readonly words: FolderWords,
    readonly timeoutMs = READ_TIMEOUT_MS,
  ) {}

  open(path: string) {
    return this.#go(path, true);
  }
  /** Asked while a path is typed too: what is no folder yet changes nothing. */
  navigate(path: string) {
    return this.#go(path, false);
  }
  retry() {
    return this.#go(this.state.selected ?? this.state.folder.id, true);
  }
  close() {
    this.#revision++;
    this.#activeAbort?.abort();
    this.#activeAbort = undefined;
  }
  select(folder: ViewerFile) {
    this.#update({ selected: folder.id });
  }
  showHidden(hidden: boolean) {
    const path = this.state.selected ?? this.state.folder.id;
    this.#listings.clear();
    this.#update({ hidden, folder: this.#tree(path), selected: path });
    return this.#go(path, true);
  }
  async load(folder: ViewerFile, signal: AbortSignal) {
    if (!folderPath(folder.id)) return;
    const revision = this.#revision;
    try {
      const listing = await readWithin((sig) => this.list(folder.id, this.state.hidden, sig), {
        ms: this.timeoutMs,
        signal,
      });
      if (signal.aborted || revision !== this.#revision) return;
      // An open level is not dropped for another: the panel would ask again.
      if (!this.#keep(listing)) {
        this.#update({ error: this.words.limit });
        return;
      }
      this.#update({
        folder: this.#tree(this.state.folder.id),
        partial: this.state.partial || listing.partial,
      });
    } catch (cause) {
      if (!signal.aborted && revision === this.#revision)
        this.#update({ error: this.#said(cause) });
    }
  }

  async #go(path: string, first: boolean) {
    if (!first && this.state.loading) return;
    this.#activeAbort?.abort();
    const controller = new AbortController();
    this.#activeAbort = controller;
    const revision = ++this.#revision;
    if (first) this.#update({ loading: true, error: "" });
    try {
      if (!this.#home && path.startsWith("~"))
        this.#home = (
          await readWithin((sig) => this.list("", this.state.hidden, sig), {
            ms: this.timeoutMs,
            signal: controller.signal,
          })
        ).home;
      if (revision !== this.#revision) return;
      const absolute =
        path === "~" ? this.#home : path.startsWith("~/") ? this.#home + path.slice(1) : path;
      let listing: Directories;
      try {
        listing = await readWithin((sig) => this.list(absolute, this.state.hidden, sig), {
          ms: this.timeoutMs,
          signal: controller.signal,
        });
      } catch (cause) {
        if (!(cause instanceof Failure) || !["not_found", "invalid"].includes(cause.code))
          throw cause;
        if (!first) return;
        listing = await readWithin((sig) => this.list(parentOf(absolute), this.state.hidden, sig), {
          ms: this.timeoutMs,
          signal: controller.signal,
        });
      }
      if (revision !== this.#revision) return;
      this.#listings.clear();
      this.#keep(listing);
      this.#update({
        folder: this.#tree(listing.path),
        selected: listing.path,
        loading: false,
        error: "",
        partial: listing.partial,
      });
    } catch (cause) {
      if (revision === this.#revision) this.#update({ loading: false, error: this.#said(cause) });
    } finally {
      if (this.#activeAbort === controller) this.#activeAbort = undefined;
    }
  }
  #update(patch: Partial<FolderBrowserState>) {
    this.state = { ...this.state, ...patch };
    this.changed(this.state);
  }
  #keep(listing: Directories) {
    if (!this.#listings.has(listing.path) && this.#listings.size >= MAX_LISTINGS) return false;
    this.#home = listing.home || this.#home;
    this.#listings.set(listing.path, listing);
    return true;
  }
  #tree(path: string, seen: ReadonlySet<string> = new Set()): ViewerFile {
    const listing = this.#listings.get(path);
    const name = path.split(/[\\/]/).filter(Boolean).at(-1) ?? path;
    if (seen.has(path) || !listing) return { id: path, name, directory: true };
    const next = new Set([...seen, path]);
    return {
      id: path,
      name,
      directory: true,
      children: listing.dirs.map((dir) => this.#tree(childPath(path, dir.name), next)),
    };
  }
  #said(cause: unknown): string {
    if (cause instanceof Failure && cause.code === "not_found") return this.words.notFound;
    if (cause instanceof Failure && cause.code === "invalid") return this.words.invalid;
    const error = cause instanceof Error ? cause.message : String(cause);
    return this.words.failed.replace("{error}", () => error);
  }
}
