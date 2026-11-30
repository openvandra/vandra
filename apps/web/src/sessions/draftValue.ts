import type { ComposerValue } from "@/components/composer";

// Storage is a boundary: malformed chips must never reach the composer.
export function validDraftValue(value: unknown): value is ComposerValue {
  return Array.isArray(value) && value.every(validPart);
}

function validPart(part: unknown): boolean {
  if (typeof part === "string") return true;
  if (!part || typeof part !== "object" || Array.isArray(part)) return false;
  const p = part as Record<string, unknown>;
  const strings = (...keys: string[]) => keys.every((key) => typeof p[key] === "string");
  const optional = (...keys: string[]) =>
    keys.every((key) => p[key] === undefined || typeof p[key] === "string");
  switch (p.type) {
    case "attachment":
      return strings("id", "name") && optional("mediaType", "preview", "detail");
    case "mention":
      return strings("trigger", "id", "label");
    case "quote":
      return strings("text") && optional("id", "source");
    case "link":
      return (
        strings("url") &&
        optional("title", "detail", "icon", "kind", "description", "image", "fetched") &&
        (p.preview === undefined || typeof p.preview === "boolean")
      );
    default:
      return false;
  }
}
