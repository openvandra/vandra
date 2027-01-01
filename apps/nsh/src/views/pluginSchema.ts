import type { PluginConfig, PluginConfigField } from "@vandra/app";
import { sanitizePluginText } from "./pluginText.ts";

export type PluginConfigScalar = boolean | number | string;

export type PluginConfigGroup = {
  readonly id: string;
  readonly title: string;
  readonly advanced: boolean;
};

export type PluginVisibleWhen = {
  readonly field: string;
  readonly equals: PluginConfigScalar;
};

export type PluginSchemaField = {
  readonly name: string;
  readonly type: "boolean" | "integer" | "string";
  readonly title: string;
  readonly description: string;
  readonly required: boolean;
  readonly defaultValue?: PluginConfigScalar;
  readonly minimum?: number;
  readonly maximum?: number;
  readonly maxLength?: number;
  readonly enumValues?: readonly string[];
  readonly secret: boolean;
  readonly group: string;
  readonly advanced: boolean;
  readonly scopes: readonly ("node" | "session")[];
  readonly unit: string;
  readonly control: "" | "provider" | "model" | "table";
  readonly table?: TableSpec;
  readonly providerField: string;
  readonly visibleWhen?: PluginVisibleWhen;
};

export type ParsedPluginSchema = {
  readonly version: 1;
  readonly groups: readonly PluginConfigGroup[];
  readonly fields: readonly PluginSchemaField[];
  readonly byName: ReadonlyMap<string, PluginSchemaField>;
};

export type ParseSchemaResult =
  | { readonly ok: true; readonly schema: ParsedPluginSchema }
  | { readonly ok: false; readonly reason: "empty" | "unsupported" };

export type DraftEntry =
  | { readonly kind: "set"; readonly value: boolean | string }
  | { readonly kind: "unset" };

export type PluginConfigDraft = Readonly<Record<string, DraftEntry>>;

export type PluginFieldError =
  | { readonly code: "required" }
  | { readonly code: "integer" }
  | { readonly code: "range"; readonly min?: number; readonly max?: number }
  | { readonly code: "maxLength"; readonly max: number }
  | { readonly code: "invalidOption" }
  | { readonly code: "plainText" }
  | { readonly code: "secretWriteBlocked" }
  | { readonly code: "providerRequired" }
  | { readonly code: "unavailableReference" };

export type PluginDraftValidation = {
  readonly dirty: boolean;
  readonly valid: boolean;
  readonly set: Readonly<Record<string, PluginConfigScalar>>;
  readonly unset: readonly string[];
  readonly errors: Readonly<Record<string, PluginFieldError>>;
};

export type FieldConflict = {
  readonly name: string;
  readonly title: string;
  readonly before?: PluginConfigScalar;
  readonly server?: PluginConfigScalar;
  readonly mine?: PluginConfigScalar;
  readonly mineUnset: boolean;
  readonly conflicted: boolean;
};

const MAX_SCHEMA_BYTES = 4096;
const MAX_FIELDS = 24;
const MAX_ENUM = 16;
const MAX_STRING_LEN = 4096;
const SAFE_INT = Number.MAX_SAFE_INTEGER;
const NAME_RE = /^[a-zA-Z][a-zA-Z0-9_]{0,47}$/;
const INT_RE = /^-?\d+$/;
// biome-ignore lint/suspicious/noControlCharactersInRegex: control characters are what this rejects.
const UNSAFE_PLAIN = /[\u0000-\u001f\u007f-\u009f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/;

const ROOT_KEYS = new Set(["type", "properties", "required", "x-ui"]);
const ROOT_UI_KEYS = new Set(["version", "groups"]);
const GROUP_KEYS = new Set(["id", "title", "advanced"]);
const FIELD_KEYS = new Set([
  "type",
  "title",
  "description",
  "default",
  "minimum",
  "maximum",
  "maxLength",
  "enum",
  "secret",
  "x-ui",
]);
const FIELD_UI_KEYS = new Set([
  "group",
  "advanced",
  "scopes",
  "unit",
  "control",
  "table",
  "provider",
  "visibleWhen",
]);
const VISIBLE_KEYS = new Set(["field", "equals"]);

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function hasOnlyKeys(obj: Record<string, unknown>, allowed: ReadonlySet<string>): boolean {
  for (const key of Object.keys(obj)) {
    if (!allowed.has(key)) return false;
  }
  return true;
}

function isPlain(value: string): boolean {
  return !UNSAFE_PLAIN.test(value);
}

function isSafeInt(value: unknown): value is number {
  return typeof value === "number" && Number.isInteger(value) && Math.abs(value) <= SAFE_INT;
}

function fieldAccepts(field: PluginSchemaField, value: unknown): value is PluginConfigScalar {
  if (field.secret) return false;
  if (field.type === "boolean") return typeof value === "boolean";
  if (field.type === "integer") {
    if (!isSafeInt(value)) return false;
    if (field.minimum !== undefined && value < field.minimum) return false;
    if (field.maximum !== undefined && value > field.maximum) return false;
    return true;
  }
  if (typeof value !== "string") return false;
  if (field.maxLength !== undefined && value.length > field.maxLength) return false;
  if (!isPlain(value)) return false;
  if (field.enumValues && !field.enumValues.includes(value)) return false;
  if (field.control !== "" && field.control !== "table" && value === "") return false;
  return true;
}

export function decodeConfigScalar(raw: Uint8Array | undefined): PluginConfigScalar | undefined {
  if (!raw || raw.byteLength === 0) return undefined;
  try {
    const parsed: unknown = JSON.parse(new TextDecoder().decode(raw));
    if (typeof parsed === "boolean" || typeof parsed === "number" || typeof parsed === "string") {
      return parsed;
    }
    return undefined;
  } catch {
    return undefined;
  }
}

export function parsePluginSchema(raw: Uint8Array | undefined): ParseSchemaResult {
  if (!raw || raw.byteLength === 0) return { ok: false, reason: "empty" };
  if (raw.byteLength > MAX_SCHEMA_BYTES) return { ok: false, reason: "unsupported" };
  let root: unknown;
  try {
    root = JSON.parse(new TextDecoder().decode(raw));
  } catch {
    return { ok: false, reason: "unsupported" };
  }
  if (!isRecord(root) || !hasOnlyKeys(root, ROOT_KEYS) || root.type !== "object") {
    return { ok: false, reason: "unsupported" };
  }
  const ui = root["x-ui"];
  if (!isRecord(ui) || !hasOnlyKeys(ui, ROOT_UI_KEYS) || ui.version !== 1) {
    return { ok: false, reason: "unsupported" };
  }
  const groups: PluginConfigGroup[] = [];
  const groupIds = new Set<string>();
  if (ui.groups !== undefined) {
    if (!Array.isArray(ui.groups) || ui.groups.length > MAX_FIELDS) {
      return { ok: false, reason: "unsupported" };
    }
    for (const item of ui.groups) {
      if (!isRecord(item) || !hasOnlyKeys(item, GROUP_KEYS)) {
        return { ok: false, reason: "unsupported" };
      }
      if (
        typeof item.id !== "string" ||
        !NAME_RE.test(item.id) ||
        groupIds.has(item.id) ||
        typeof item.title !== "string" ||
        !item.title.trim()
      ) {
        return { ok: false, reason: "unsupported" };
      }
      if (item.advanced !== undefined && typeof item.advanced !== "boolean") {
        return { ok: false, reason: "unsupported" };
      }
      groupIds.add(item.id);
      groups.push({
        id: item.id,
        title: sanitizePluginText(item.title, 128),
        advanced: Boolean(item.advanced),
      });
    }
  }
  if (!isRecord(root.properties)) return { ok: false, reason: "unsupported" };
  const entries = Object.entries(root.properties);
  if (entries.length === 0 || entries.length > MAX_FIELDS) {
    return { ok: false, reason: "unsupported" };
  }
  const required = new Set<string>();
  if (root.required !== undefined) {
    if (!Array.isArray(root.required)) return { ok: false, reason: "unsupported" };
    for (const name of root.required) {
      if (typeof name !== "string" || required.has(name) || !Object.hasOwn(root.properties, name)) {
        return { ok: false, reason: "unsupported" };
      }
      required.add(name);
    }
  }

  const fields: PluginSchemaField[] = [];
  const byName = new Map<string, PluginSchemaField>();
  for (const [name, rawField] of entries) {
    if (!NAME_RE.test(name) || !isRecord(rawField) || !hasOnlyKeys(rawField, FIELD_KEYS)) {
      return { ok: false, reason: "unsupported" };
    }
    const type = rawField.type;
    if (type !== "boolean" && type !== "integer" && type !== "string") {
      return { ok: false, reason: "unsupported" };
    }
    if (typeof rawField.title !== "string" || !rawField.title.trim()) {
      return { ok: false, reason: "unsupported" };
    }
    if (rawField.description !== undefined && typeof rawField.description !== "string") {
      return { ok: false, reason: "unsupported" };
    }
    const secret = Boolean(rawField.secret);
    if (rawField.secret !== undefined && typeof rawField.secret !== "boolean") {
      return { ok: false, reason: "unsupported" };
    }
    const fieldUI = rawField["x-ui"];
    if (!isRecord(fieldUI) || !hasOnlyKeys(fieldUI, FIELD_UI_KEYS)) {
      return { ok: false, reason: "unsupported" };
    }
    if (
      !Array.isArray(fieldUI.scopes) ||
      fieldUI.scopes.length === 0 ||
      fieldUI.scopes.length > 2
    ) {
      return { ok: false, reason: "unsupported" };
    }
    const scopes: ("node" | "session")[] = [];
    for (const scope of fieldUI.scopes) {
      if ((scope !== "node" && scope !== "session") || scopes.includes(scope)) {
        return { ok: false, reason: "unsupported" };
      }
      scopes.push(scope);
    }
    const group = typeof fieldUI.group === "string" ? fieldUI.group : "";
    if (
      fieldUI.group !== undefined &&
      (typeof fieldUI.group !== "string" || (group && !groupIds.has(group)))
    ) {
      return { ok: false, reason: "unsupported" };
    }
    if (fieldUI.advanced !== undefined && typeof fieldUI.advanced !== "boolean") {
      return { ok: false, reason: "unsupported" };
    }
    const unit = typeof fieldUI.unit === "string" ? sanitizePluginText(fieldUI.unit, 64) : "";
    if (fieldUI.unit !== undefined && (typeof fieldUI.unit !== "string" || type !== "integer")) {
      return { ok: false, reason: "unsupported" };
    }
    const control = fieldUI.control === undefined ? "" : fieldUI.control;
    if (control !== "" && control !== "provider" && control !== "model" && control !== "table") {
      return { ok: false, reason: "unsupported" };
    }
    const table = parseTable(fieldUI.table);
    if (control === "table" ? !table : fieldUI.table !== undefined)
      return { ok: false, reason: "unsupported" };
    const providerField = typeof fieldUI.provider === "string" ? fieldUI.provider : "";
    if (
      fieldUI.provider !== undefined &&
      (typeof fieldUI.provider !== "string" || control !== "model")
    ) {
      return { ok: false, reason: "unsupported" };
    }
    if (type !== "integer" && (rawField.minimum !== undefined || rawField.maximum !== undefined)) {
      return { ok: false, reason: "unsupported" };
    }
    if (
      type !== "string" &&
      (secret || rawField.enum !== undefined || rawField.maxLength !== undefined || control !== "")
    ) {
      return { ok: false, reason: "unsupported" };
    }

    let minimum: number | undefined;
    let maximum: number | undefined;
    let maxLength: number | undefined;
    let enumValues: string[] | undefined;

    if (type === "integer") {
      if (rawField.minimum !== undefined) {
        if (!isSafeInt(rawField.minimum)) return { ok: false, reason: "unsupported" };
        minimum = rawField.minimum;
      }
      if (rawField.maximum !== undefined) {
        if (!isSafeInt(rawField.maximum)) return { ok: false, reason: "unsupported" };
        maximum = rawField.maximum;
      }
      if (minimum !== undefined && maximum !== undefined && minimum > maximum) {
        return { ok: false, reason: "unsupported" };
      }
    }
    if (type === "string") {
      if (
        !isSafeInt(rawField.maxLength) ||
        rawField.maxLength < 1 ||
        rawField.maxLength > MAX_STRING_LEN
      ) {
        return { ok: false, reason: "unsupported" };
      }
      maxLength = rawField.maxLength;
      if (
        secret &&
        (required.has(name) ||
          rawField.default !== undefined ||
          rawField.enum !== undefined ||
          control !== "")
      ) {
        return { ok: false, reason: "unsupported" };
      }
      if (control !== "" && (rawField.enum !== undefined || rawField.default !== undefined)) {
        return { ok: false, reason: "unsupported" };
      }
      if (rawField.enum !== undefined) {
        if (
          !Array.isArray(rawField.enum) ||
          rawField.enum.length === 0 ||
          rawField.enum.length > MAX_ENUM
        ) {
          return { ok: false, reason: "unsupported" };
        }
        const seen = new Set<string>();
        enumValues = [];
        for (const item of rawField.enum) {
          if (
            typeof item !== "string" ||
            item.length > maxLength ||
            !isPlain(item) ||
            seen.has(item)
          ) {
            return { ok: false, reason: "unsupported" };
          }
          seen.add(item);
          enumValues.push(item);
        }
      }
    }

    let visibleWhen: PluginVisibleWhen | undefined;
    if (fieldUI.visibleWhen !== undefined) {
      const vw = fieldUI.visibleWhen;
      if (!isRecord(vw) || !hasOnlyKeys(vw, VISIBLE_KEYS) || typeof vw.field !== "string") {
        return { ok: false, reason: "unsupported" };
      }
      if (
        typeof vw.equals !== "boolean" &&
        typeof vw.equals !== "number" &&
        typeof vw.equals !== "string"
      ) {
        return { ok: false, reason: "unsupported" };
      }
      visibleWhen = { field: vw.field, equals: vw.equals };
    }

    const field: PluginSchemaField = {
      name,
      type,
      title: sanitizePluginText(rawField.title, 128),
      description: sanitizePluginText(rawField.description, 256),
      required: required.has(name),
      minimum,
      maximum,
      maxLength,
      enumValues,
      secret,
      group,
      advanced: Boolean(fieldUI.advanced),
      scopes,
      unit,
      control,
      table,
      providerField,
      visibleWhen,
    };
    const defaultValue = rawField.default;
    if (defaultValue !== undefined && !fieldAccepts(field, defaultValue)) {
      return { ok: false, reason: "unsupported" };
    }
    const validated = { ...field, defaultValue };
    fields.push(validated);
    byName.set(name, validated);
  }

  // Validate linked provider references and visibleWhen chains (missing targets or cycles).
  for (const field of fields) {
    if (field.control === "model") {
      const provider = byName.get(field.providerField);
      if (provider?.control !== "provider") {
        return { ok: false, reason: "unsupported" };
      }
    }
    let cur: PluginSchemaField | undefined = field;
    const seen = new Set<string>();
    while (cur?.visibleWhen) {
      if (seen.has(cur.name)) return { ok: false, reason: "unsupported" };
      seen.add(cur.name);
      const target = byName.get(cur.visibleWhen.field);
      if (!target || target.secret || !fieldAccepts(target, cur.visibleWhen.equals)) {
        return { ok: false, reason: "unsupported" };
      }
      cur = target;
    }
  }

  return { ok: true, schema: { version: 1, groups, fields, byName } };
}

export function indexConfigFields(
  config: PluginConfig | undefined,
): ReadonlyMap<string, PluginConfigField> {
  const map = new Map<string, PluginConfigField>();
  for (const field of config?.fields ?? []) map.set(field.name, field);
  return map;
}

export function effectiveDraftValue(
  field: PluginSchemaField,
  state: PluginConfigField | undefined,
  draft: PluginConfigDraft,
): PluginConfigScalar | undefined {
  if (field.secret) return undefined;
  const entry = draft[field.name];
  if (entry?.kind === "unset") return decodeConfigScalar(state?.restoreJson);
  if (entry?.kind === "set") {
    if (field.type === "boolean") return Boolean(entry.value);
    if (field.type === "integer") {
      const text = String(entry.value).trim();
      if (!INT_RE.test(text)) return undefined;
      const n = Number(text);
      return Number.isSafeInteger(n) ? n : undefined;
    }
    return String(entry.value);
  }
  return decodeConfigScalar(state?.effectiveJson);
}

export function isSchemaFieldVisible(
  schema: ParsedPluginSchema,
  states: ReadonlyMap<string, PluginConfigField>,
  draft: PluginConfigDraft,
  name: string,
): boolean {
  let cur = schema.byName.get(name);
  const serverVisible = states.get(name)?.visible;
  if (!cur || serverVisible === undefined) return false;
  let hasDraftCondition = false;
  const visited = new Set<string>();
  while (cur.visibleWhen) {
    if (visited.has(cur.name)) return false;
    visited.add(cur.name);
    const parent = schema.byName.get(cur.visibleWhen.field);
    if (!parent) return false;
    const state = states.get(parent.name);
    if (!state) return false;
    const val = effectiveDraftValue(parent, state, state.editable ? draft : {});
    if (val !== cur.visibleWhen.equals) return false;
    if (state.editable && val !== decodeConfigScalar(state.effectiveJson)) hasDraftCondition = true;
    cur = parent;
  }
  return hasDraftCondition || serverVisible;
}

export function visiblePluginGroups(
  schema: ParsedPluginSchema,
  states: ReadonlyMap<string, PluginConfigField>,
  draft: PluginConfigDraft,
) {
  type Section = { id: string; title: string; fields: PluginSchemaField[] };
  const basic: Section[] = [];
  const advanced: Section[] = [];
  const visible = schema.fields.filter((field) =>
    isSchemaFieldVisible(schema, states, draft, field.name),
  );
  const ungrouped = { id: "", title: "", advanced: false };
  for (const group of [ungrouped, ...schema.groups]) {
    const regular: PluginSchemaField[] = [];
    const extra: PluginSchemaField[] = [];
    for (const field of visible) {
      if (field.group !== group.id) continue;
      if (group.advanced || field.advanced) extra.push(field);
      else regular.push(field);
    }
    const { id, title } = group;
    if (regular.length) basic.push({ id, title, fields: regular });
    if (extra.length) advanced.push({ id, title, fields: extra });
  }
  return { basic, advanced };
}

export function draftDisplayInput(
  field: PluginSchemaField,
  state: PluginConfigField | undefined,
  draft: PluginConfigDraft,
): string | boolean {
  if (field.secret) return "";
  const entry = draft[field.name];
  if (entry?.kind === "set") return entry.value;
  const scalar =
    entry?.kind === "unset"
      ? decodeConfigScalar(state?.restoreJson)
      : decodeConfigScalar(state?.effectiveJson);
  if (field.type === "boolean") return scalar === true;
  return scalar === undefined ? "" : String(scalar);
}

export function setDraftField(
  schema: ParsedPluginSchema,
  states: ReadonlyMap<string, PluginConfigField>,
  draft: PluginConfigDraft,
  name: string,
  value: boolean | string,
  retainOriginal = false,
): PluginConfigDraft {
  const field = schema.byName.get(name);
  if (!field || field.secret) return draft;
  const next: Record<string, DraftEntry> = { ...draft };
  if (field.table && !field.required && value === "")
    return unsetDraftField(schema, states, draft, name);
  const serverLocal = decodeConfigScalar(states.get(name)?.localJson);
  let matchesServer = false;
  if (serverLocal !== undefined) {
    if (field.type === "boolean") matchesServer = value === serverLocal;
    else if (field.type === "integer") matchesServer = String(value).trim() === String(serverLocal);
    else matchesServer = value === serverLocal;
  }
  if (matchesServer && !retainOriginal) delete next[name];
  else next[name] = { kind: "set", value };

  // Changing a provider clears any linked model selection so stale pairs are not sent.
  if (field.control === "provider") {
    for (const candidate of schema.fields) {
      if (candidate.control === "model" && candidate.providerField === name) {
        if (decodeConfigScalar(states.get(candidate.name)?.localJson) !== undefined) {
          next[candidate.name] = { kind: "unset" };
        } else {
          delete next[candidate.name];
        }
      }
    }
  }
  return next;
}

export function unsetDraftField(
  schema: ParsedPluginSchema,
  states: ReadonlyMap<string, PluginConfigField>,
  draft: PluginConfigDraft,
  name: string,
): PluginConfigDraft {
  const field = schema.byName.get(name);
  if (!field || field.secret) return draft;
  const next: Record<string, DraftEntry> = { ...draft };
  const hasServerLocal = decodeConfigScalar(states.get(name)?.localJson) !== undefined;
  if (hasServerLocal) next[name] = { kind: "unset" };
  else delete next[name];
  if (field.control === "provider") {
    for (const candidate of schema.fields) {
      if (candidate.control === "model" && candidate.providerField === name) {
        if (decodeConfigScalar(states.get(candidate.name)?.localJson) !== undefined) {
          next[candidate.name] = { kind: "unset" };
        } else {
          delete next[candidate.name];
        }
      }
    }
  }
  return next;
}

export type ReferenceCatalog = {
  readonly providers: readonly { readonly id: string; readonly models: readonly string[] }[];
};

export function validatePluginDraft(
  schema: ParsedPluginSchema,
  states: ReadonlyMap<string, PluginConfigField>,
  draft: PluginConfigDraft,
  catalog?: ReferenceCatalog,
): PluginDraftValidation {
  const set: Record<string, PluginConfigScalar> = {};
  const unset: string[] = [];
  const errors: Record<string, PluginFieldError> = {};

  for (const field of schema.fields) {
    const entry = draft[field.name];
    const state = states.get(field.name);
    if (field.secret) {
      if (entry) errors[field.name] = { code: "secretWriteBlocked" };
      continue;
    }
    const visible = isSchemaFieldVisible(schema, states, draft, field.name);
    if (!visible || !state?.editable) continue;

    if (entry?.kind === "unset") {
      const restored = decodeConfigScalar(state?.restoreJson);
      if (field.required && restored === undefined) {
        errors[field.name] = { code: "required" };
      } else if (decodeConfigScalar(state?.localJson) !== undefined) {
        unset.push(field.name);
      }
      continue;
    }

    if (entry?.kind === "set") {
      if (field.type === "boolean") {
        set[field.name] = Boolean(entry.value);
      } else if (field.type === "integer") {
        const text = String(entry.value).trim();
        if (text === "") {
          errors[field.name] = { code: "integer" };
          continue;
        }
        if (!INT_RE.test(text)) {
          errors[field.name] = { code: "integer" };
          continue;
        }
        const n = Number(text);
        const normalized = n === 0 ? 0 : n;
        if (!Number.isSafeInteger(normalized)) {
          errors[field.name] = { code: "range", min: field.minimum, max: field.maximum };
          continue;
        }
        if (
          (field.minimum !== undefined && normalized < field.minimum) ||
          (field.maximum !== undefined && normalized > field.maximum)
        ) {
          errors[field.name] = { code: "range", min: field.minimum, max: field.maximum };
          continue;
        }
        set[field.name] = normalized;
      } else {
        const text = String(entry.value);
        if (!isPlain(text)) {
          errors[field.name] = { code: "plainText" };
          continue;
        }
        if (field.maxLength !== undefined && text.length > field.maxLength) {
          errors[field.name] = { code: "maxLength", max: field.maxLength };
          continue;
        }
        if (field.enumValues && !field.enumValues.includes(text)) {
          errors[field.name] = { code: "invalidOption" };
          continue;
        }
        if (
          (field.required || (field.control !== "" && field.control !== "table")) &&
          text === ""
        ) {
          errors[field.name] = { code: "required" };
          continue;
        }
        set[field.name] = text;
      }
    } else if (field.required) {
      const eff = decodeConfigScalar(state?.effectiveJson);
      if (eff === undefined || eff === "") {
        errors[field.name] = { code: "required" };
      }
    }
  }

  // Validate linked provider/model references when edited.
  for (const field of schema.fields) {
    if (errors[field.name] || field.control === "") continue;
    if (!isSchemaFieldVisible(schema, states, draft, field.name)) continue;
    const val = effectiveDraftValue(field, states.get(field.name), draft);
    if (field.control === "provider" && draft[field.name]?.kind === "set") {
      if (typeof val !== "string" || !val) {
        errors[field.name] = { code: "required" };
      } else if (catalog && !catalog.providers.some((p) => p.id === val)) {
        errors[field.name] = { code: "unavailableReference" };
      }
    }
    if (
      field.control === "model" &&
      (draft[field.name]?.kind === "set" || draft[field.providerField])
    ) {
      if (typeof val === "string" && val !== "") {
        const providerField = schema.byName.get(field.providerField);
        const providerVal = providerField
          ? effectiveDraftValue(providerField, states.get(providerField.name), draft)
          : undefined;
        if (typeof providerVal !== "string" || !providerVal) {
          errors[field.name] = { code: "providerRequired" };
        } else if (catalog) {
          const provider = catalog.providers.find((p) => p.id === providerVal);
          if (!provider || (provider.models.length > 0 && !provider.models.includes(val))) {
            errors[field.name] = { code: "unavailableReference" };
          }
        }
      }
    }
  }

  const dirty = Object.keys(set).length > 0 || unset.length > 0 || Object.keys(errors).length > 0;
  return {
    dirty,
    valid: Object.keys(errors).length === 0,
    set,
    unset,
    errors,
  };
}

export function detectConfigConflicts(
  schema: ParsedPluginSchema,
  before: PluginConfig,
  current: PluginConfig,
  draft: PluginConfigDraft,
): readonly FieldConflict[] {
  const prevMap = indexConfigFields(before);
  const currMap = indexConfigFields(current);
  const out: FieldConflict[] = [];
  for (const field of schema.fields) {
    const entry = draft[field.name];
    if (field.secret || !entry || !isSchemaFieldVisible(schema, prevMap, draft, field.name)) {
      continue;
    }
    const previous = prevMap.get(field.name);
    const latest = currMap.get(field.name);
    const beforeVal = decodeConfigScalar(previous?.localJson);
    const serverVal = decodeConfigScalar(latest?.localJson);
    const inheritedChanged =
      beforeVal === undefined &&
      serverVal === undefined &&
      decodeConfigScalar(previous?.effectiveJson) !== decodeConfigScalar(latest?.effectiveJson);
    const mineUnset = entry.kind === "unset";
    const mine = mineUnset ? undefined : effectiveDraftValue(field, prevMap.get(field.name), draft);
    if (mine === beforeVal || (!mineUnset && mine === undefined)) continue;
    out.push({
      name: field.name,
      title: field.title,
      before: beforeVal,
      server: serverVal ?? decodeConfigScalar(latest?.effectiveJson),
      mine,
      mineUnset,
      conflicted: inheritedChanged || (beforeVal !== serverVal && mine !== serverVal),
    });
  }
  return out;
}

export function keepNonConflictingDraft(
  conflicts: readonly FieldConflict[],
  draft: PluginConfigDraft,
): PluginConfigDraft {
  const next: Record<string, DraftEntry> = {};
  const blocked = new Set(conflicts.filter((c) => c.conflicted).map((c) => c.name));
  for (const [name, entry] of Object.entries(draft)) {
    if (!blocked.has(name)) next[name] = entry;
  }
  return next;
}

export function supportsSessionConfig(config?: PluginConfig) {
  if (!config) return false;
  const parsed = parsePluginSchema(config.schemaJson);
  return parsed.ok && parsed.schema.fields.some((field) => field.scopes.includes("session"));
}

export type TableSpec = {
  maxRows: number;
  columns: { title: Record<string, string>; separator: string; initial: string }[];
};

function parseTable(raw: unknown): TableSpec | undefined {
  if (
    !isRecord(raw) ||
    !hasOnlyKeys(raw, new Set(["maxRows", "columns"])) ||
    !isSafeInt(raw.maxRows) ||
    raw.maxRows < 1 ||
    raw.maxRows > 64 ||
    !Array.isArray(raw.columns) ||
    raw.columns.length < 2 ||
    raw.columns.length > 8
  )
    return;
  const columns: TableSpec["columns"] = [];
  let reserved = ",";
  for (let i = raw.columns.length - 1; i >= 0; i--) {
    const col: unknown = raw.columns[i];
    if (
      !isRecord(col) ||
      !hasOnlyKeys(col, new Set(["title", "separator", "initial"])) ||
      !isRecord(col.title) ||
      !col.title.en ||
      Object.keys(col.title).length > 16
    )
      return;
    const title: Record<string, string> = Object.create(null);
    for (const [locale, label] of Object.entries(col.title)) {
      if (
        !locale ||
        locale.length > 128 ||
        !isPlain(locale) ||
        typeof label !== "string" ||
        !label ||
        label.length > 128 ||
        !isPlain(label)
      )
        return;
      title[locale] = label;
    }
    const initial = col.initial === undefined ? "" : col.initial;
    const separator = col.separator === undefined ? "" : col.separator;
    if (
      typeof initial !== "string" ||
      initial.length > 128 ||
      !isPlain(initial) ||
      [...reserved].some((ch) => initial.includes(ch))
    )
      return;
    if (
      typeof separator !== "string" ||
      (i === 0
        ? separator !== ""
        : separator.length !== 1 || !"/=|:;".includes(separator) || reserved.includes(separator))
    )
      return;
    columns.unshift({ title, initial, separator });
    reserved += separator;
  }
  return { columns, maxRows: raw.maxRows };
}

export function tableRows(table: TableSpec, value: string): string[][] | undefined {
  if (!value) return [];
  const rows: string[][] = [];
  for (const row of value.split(",", table.maxRows + 1)) {
    if (rows.length === table.maxRows) return;
    let rest = row.trim();
    const cells: string[] = [];
    for (const col of table.columns.slice(1)) {
      const at = rest.indexOf(col.separator);
      if (at < 0) return;
      cells.push(rest.slice(0, at));
      rest = rest.slice(at + 1);
    }
    cells.push(rest);
    rows.push(cells);
  }
  return rows;
}

export function tableValue(table: TableSpec, rows: string[][]): string {
  return rows
    .map((cells) => table.columns.map((col, i) => col.separator + cells[i]).join(""))
    .join(", ");
}
