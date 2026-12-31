import type { PluginConfig } from "@vandra/app";
import {
  type DraftEntry,
  detectConfigConflicts,
  type FieldConflict,
  indexConfigFields,
  isSchemaFieldVisible,
  keepNonConflictingDraft,
  type PluginConfigDraft,
  parsePluginSchema,
} from "../views/pluginSchema.ts";

export type PluginEdit = {
  readonly base: PluginConfig;
  readonly generation: string;
  readonly fields: PluginConfigDraft;
};

function sameBytes(a: Uint8Array, b: Uint8Array) {
  if (a === b) return true;
  if (a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

export function sameSchema(a: PluginConfig, b: PluginConfig) {
  return a.schemaRevision === b.schemaRevision && sameBytes(a.schemaJson, b.schemaJson);
}

function editableFieldNames(config: PluginConfig) {
  const parsed = parsePluginSchema(config.schemaJson);
  if (!parsed.ok) return undefined;
  const states = indexConfigFields(config);
  const editable = new Set<string>();
  for (const field of parsed.schema.fields) {
    if (!field.secret && states.get(field.name)?.editable) editable.add(field.name);
  }
  return editable;
}

export function sameVersion(edit: PluginEdit, config: PluginConfig, generation: string) {
  if (
    edit.generation !== generation ||
    edit.base.revision !== config.revision ||
    edit.base.parentRevision !== config.parentRevision ||
    !sameSchema(edit.base, config)
  ) {
    return false;
  }
  const editable = editableFieldNames(config);
  return editable !== undefined && Object.keys(edit.fields).every((name) => editable.has(name));
}

export function visibleDraft(
  edit: PluginEdit | undefined,
  config: PluginConfig,
): PluginConfigDraft {
  if (!edit || !sameSchema(edit.base, config)) return {};
  const editable = editableFieldNames(config);
  if (!editable) return {};
  const next: Record<string, DraftEntry> = {};
  for (const [name, entry] of Object.entries(edit.fields)) {
    if (editable.has(name)) next[name] = entry;
  }
  return next;
}

export function draftConflicts(
  edit: PluginEdit | undefined,
  config: PluginConfig,
): readonly FieldConflict[] {
  const visible = visibleDraft(edit, config);
  if (!edit || !Object.keys(visible).length) return [];
  const parsed = parsePluginSchema(config.schemaJson);
  if (!parsed.ok) return [];
  return detectConfigConflicts(parsed.schema, edit.base, config, visible);
}

export function keepableDraft(
  edit: PluginEdit | undefined,
  config: PluginConfig,
): PluginConfigDraft {
  const visible = visibleDraft(edit, config);
  if (!Object.keys(visible).length) return {};
  const parsed = parsePluginSchema(config.schemaJson);
  if (!parsed.ok) return {};
  const kept = keepNonConflictingDraft(draftConflicts(edit, config), visible);
  const states = indexConfigFields(config);
  return Object.fromEntries(
    Object.entries(kept).filter(([name]) =>
      isSchemaFieldVisible(parsed.schema, states, kept, name),
    ),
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
    if (previous && !sameVersion(previous, config, generation)) return false;
    const parsed = parsePluginSchema(config.schemaJson);
    if (!parsed.ok) return false;
    if (!Object.keys(fields).length) {
      this.discard(key);
      return true;
    }
    const editable = editableFieldNames(config);
    if (!editable) return false;
    const safe = Object.fromEntries(Object.entries(fields).filter(([name]) => editable.has(name)));
    if (!Object.keys(safe).length) return false;
    const publicFields = new Set(parsed.schema.fields.filter((f) => !f.secret).map((f) => f.name));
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

  keepNonConflicting(key: string, config: PluginConfig, generation: string) {
    const edit = this.get(key);
    if (!edit) return false;
    const kept = keepableDraft(edit, config);
    if (!Object.keys(kept).length) return false;
    this.#edits.delete(key);
    if (!this.update(key, config, generation, kept)) {
      this.#notify();
      return false;
    }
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
    if (edit.generation === generation && sameSchema(edit.base, current)) {
      this.#edits.delete(key);
      if (!this.update(key, current, generation, remaining)) this.#notify();
      return;
    }
    this.#edits.set(key, { ...edit, fields: remaining });
    this.#notify();
  }

  clear(networkId?: string) {
    for (const key of this.#edits.keys()) {
      if (!networkId || key.startsWith(`${networkId}\0`)) this.#edits.delete(key);
    }
    this.#notify();
  }
}
