import type { ComposerPart } from "agentui/native";
import { type Attached, type FileLimits, OWN_FILES, validateFiles } from "./client/files.ts";

export class ComposerFiles {
  #files = new Map<string, Attached>();
  #next = 0;
  constructor(private limits: FileLimits = OWN_FILES) {}
  sync(value: ComposerPart[]) {
    const kept = new Set(value.flatMap((p) => (p.attachment ? [p.attachment.id] : [])));
    for (const id of this.#files.keys()) if (!kept.has(id)) this.#files.delete(id);
  }
  add(value: ComposerPart[], files: Attached[]): ComposerPart[] {
    this.sync(value);
    validateFiles([...this.#files.values(), ...files], this.limits);
    const next = [...value];
    for (const file of files) {
      const id = `file-${++this.#next}`;
      this.#files.set(id, file);
      next.push({ attachment: { id, name: file.name, mime: file.type } });
    }
    return next;
  }
  files(value: ComposerPart[]): Attached[] {
    const ids = value.flatMap((p) => (p.attachment ? [p.attachment.id] : []));
    if (ids.length > this.limits.files)
      throw new Error(`Attach at most ${this.limits.files} files.`);
    return ids.map((id) => {
      const file = this.#files.get(id);
      if (!file) throw new Error("An attachment is no longer available. Choose it again.");
      return file;
    });
  }
  held(): ReadonlyMap<string, Attached> {
    return this.#files;
  }
  // restore takes the files of a draft that is shown again, under their ids.
  restore(files: ReadonlyMap<string, Attached> = new Map()) {
    this.#files = new Map(files);
    for (const id of files.keys())
      this.#next = Math.max(this.#next, Number(id.replace("file-", "")) || 0);
  }
  clear() {
    this.#files.clear();
  }
}
