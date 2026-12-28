export type ConfigValue = string | boolean | number | ConfigObject | ConfigValue[];
export type ConfigObject = { [key: string]: ConfigValue };
export type ConfigSchema = {
  type: "object" | "string" | "boolean" | "integer" | "array";
  title?: string;
  description?: string;
  properties?: Record<string, ConfigSchema>;
  required?: string[];
  items?: ConfigSchema;
  enum?: string[];
  maxLength?: number;
  maxItems?: number;
  secret?: boolean;
};
export type ConfigForm = { values: ConfigObject; secrets: Record<string, string> };
export function configDefaults(schema: ConfigSchema): ConfigValue {
  if (schema.type === "object")
    return Object.fromEntries(
      Object.entries(schema.properties ?? {})
        .filter(([, s]) => !s.secret)
        .map(([k, s]) => [k, configDefaults(s)]),
    );
  if (schema.type === "array") return [];
  if (schema.type === "boolean") return false;
  if (schema.type === "integer") return 0;
  return schema.enum?.[0] ?? "";
}
export function configProblem(
  schema: ConfigSchema,
  form: ConfigForm,
  held: Record<string, boolean>,
  requireSecrets = true,
): string | undefined {
  const walk = (
    s: ConfigSchema,
    value: ConfigValue | undefined,
    path: string,
    required: boolean,
  ): string | undefined => {
    if (s.secret) {
      const edit = form.secrets[path];
      if (edit !== undefined && new TextEncoder().encode(edit).length > s.maxLength!) return path;
      return requireSecrets && required && !(Object.hasOwn(form.secrets, path) ? edit : held[path])
        ? path
        : undefined;
    }
    if (value === undefined) return required ? path : undefined;
    if (s.type === "object") {
      if (!value || typeof value !== "object" || Array.isArray(value)) return path;
      for (const [k, field] of Object.entries(s.properties ?? {})) {
        const problem = walk(field, value[k], `${path}/${k}`, s.required?.includes(k) ?? false);
        if (problem) return problem;
      }
    } else if (s.type === "array") {
      if (!Array.isArray(value) || value.length > (s.maxItems ?? 0)) return path;
      for (let i = 0; i < value.length; i++) {
        const problem = walk(s.items!, value[i], `${path}/${i}`, true);
        if (problem) return problem;
      }
    } else if (s.type === "string") {
      if (
        typeof value !== "string" ||
        (required && !value) ||
        new TextEncoder().encode(value).length > s.maxLength! ||
        (s.enum && !s.enum.includes(value))
      )
        return path;
    } else if (
      s.type === "boolean"
        ? typeof value !== "boolean"
        : typeof value !== "number" || !Number.isSafeInteger(value)
    )
      return path;
    return undefined;
  };
  return walk(schema, form.values, "", true);
}
// Reindex edited secret paths when removing a list row. Secrets of the removed
// row are discarded, so they can never be applied to its successor.
export function removeConfigRow<T>(
  secrets: Record<string, T>,
  path: string,
  index: number,
): Record<string, T> {
  return Object.fromEntries(
    Object.entries(secrets).flatMap(([key, value]) => {
      if (!key.startsWith(`${path}/`)) return [[key, value]];
      const [row, ...rest] = key.slice(path.length + 1).split("/");
      const n = Number(row);
      return n === index ? [] : [[`${path}/${n > index ? n - 1 : n}/${rest.join("/")}`, value]];
    }),
  );
}
export function configurationChanged(
  values: ConfigObject,
  held: ConfigObject,
  secrets: Record<string, string>,
): boolean {
  return Object.keys(secrets).length > 0 || canonicalConfig(values) !== canonicalConfig(held);
}

function canonicalConfig(value: ConfigValue): string {
  if (Array.isArray(value)) return `[${value.map(canonicalConfig).join(",")}]`;
  if (value !== null && typeof value === "object")
    return `{${Object.keys(value)
      .sort()
      .map((key) => `${JSON.stringify(key)}:${canonicalConfig(value[key]!)}`)
      .join(",")}}`;
  return JSON.stringify(value);
}

export function configFieldLabel(
  schema: ConfigSchema,
  path: string,
): { field: string; row?: number } {
  let current = schema;
  let row: number | undefined;
  for (const part of path.split("/").slice(1)) {
    if (current.type === "array") {
      row = Number(part) + 1;
      current = current.items!;
    } else current = current.properties![part]!;
  }
  return {
    field: current.title ?? path.split("/").at(-1) ?? "",
    ...(row === undefined ? {} : { row }),
  };
}
