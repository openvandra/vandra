import type { SecretField } from "@vandra/app";

// The Node's bounds on a value: one line, or several, as a private key.
export const maxSecretLine = 8 << 10;
export const maxSecretText = 64 << 10;

const bytes = (s: string) => new TextEncoder().encode(s).length;

// secretProblem is why a value cannot be given for field, if it cannot:
// the Node refuses the same, but saying so before sending keeps the value
// from leaving the page for nothing.
export function secretProblem(
  field: Pick<SecretField, "multiline">,
  value: string,
): "empty" | "lines" | "long" | undefined {
  if (value === "") return "empty";
  if (!field.multiline && /[\r\n]/.test(value)) return "lines";
  if (bytes(value) > (field.multiline ? maxSecretText : maxSecretLine)) return "long";
}

// secretsReady says whether every field has a value the Node takes.
export const secretsReady = (
  fields: Pick<SecretField, "name" | "multiline">[],
  values: Record<string, string>,
) => fields.length > 0 && fields.every((f) => !secretProblem(f, values[f.name] ?? ""));

// secretPage is the page a card links to, with the host it names, if url
// is one a card may open: http or https, with no user in it.
export function secretPage(url: string): { href: string; host: string } | undefined {
  if (!url) return;
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return;
  }
  if ((u.protocol !== "https:" && u.protocol !== "http:") || !u.host || u.username || u.password)
    return;
  return { href: u.href, host: u.host };
}
