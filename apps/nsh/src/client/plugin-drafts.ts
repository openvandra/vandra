import type { PluginConfig } from "@vandra/app";
import { type PluginConfigDraft, parsePluginSchema } from "../views/pluginSchema.ts";

export type PluginEdit = {
  readonly base: PluginConfig;
  readonly generation: string;
  readonly fields: PluginConfigDraft;
};

export function sameVersion(edit: PluginEdit, config: PluginConfig, generation: string) {
  return (
    edit.generation === generation &&
    edit.base.revision === config.revision &&
    edit.base.parentRevision === config.parentRevision &&
    edit.base.schemaRevision === config.schemaRevision
  );
}

// Clean entries are removed immediately. Never evict another unsaved form.
export class PluginDrafts {
  #edits = new Map<string, PluginEdit>();
  #listeners = new Set<() => void>();

  watch(listener: () => void) {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  #notify() {
    for (const listener of this.#listeners) listener();
  }

  get(key: string) {
    return this.#edits.get(key);
  }

  full(key: string) {
    return !this.#edits.has(key) && this.#edits.size >= 24;
  }

  update(key: string, config: PluginConfig, generation: string, fields: PluginConfigDraft) {
    const previous = this.get(key);
    if (this.full(key)) return false;
    const base = previous?.base ?? config;
    const parsed = parsePluginSchema(base.schemaJson);
    if (!parsed.ok) return false;
    const publicFields = new Set(parsed.schema.fields.filter((f) => !f.secret).map((f) => f.name));
    const safe = Object.fromEntries(
      Object.entries(fields).filter(([name]) => publicFields.has(name)),
    );
    if (!Object.keys(safe).length) {
      this.discard(key);
      return true;
    }
    this.#edits.set(key, {
      base: previous?.base ?? {
        ...config,
        fields: config.fields.filter((field) => publicFields.has(field.name)),
      },
      generation: previous?.generation ?? generation,
      fields: safe,
    });
    this.#notify();
    return true;
  }

  discard(key: string) {
    if (this.#edits.delete(key)) this.#notify();
  }

  // Entries are immutable. Even editing away and back creates a different entry.
  acknowledge(
    key: string,
    submitted: PluginConfigDraft,
    current: PluginConfig,
    generation: string,
  ) {
    const edit = this.get(key);
    if (!edit) return;
    const remaining = Object.fromEntries(
      Object.entries(edit.fields).filter(([name, entry]) => submitted[name] !== entry),
    );
    if (!Object.keys(remaining).length) return this.discard(key);
    if (edit.generation === generation && edit.base.schemaRevision === current.schemaRevision)
      this.#edits.delete(key);
    this.update(key, current, generation, remaining);
  }

  clear(networkId?: string) {
    for (const key of this.#edits.keys()) {
      if (!networkId || key.startsWith(`${networkId}\0`)) this.#edits.delete(key);
    }
    this.#notify();
  }
}
