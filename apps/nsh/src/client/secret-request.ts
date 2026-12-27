import type { Request, SecretField } from "@vandra/app";

// The Node's bounds on a value: one line, or several, as a private key.
export const maxSecretLine = 8 << 10;
export const maxSecretText = 64 << 10;

const bytes = (s: string) => new TextEncoder().encode(s).length;

// secretProblem is why a value cannot be given for field, if it cannot: the
// Node refuses the same, but then the value has left the device for nothing.
export function secretProblem(
  field: Pick<SecretField, "multiline">,
  value: string,
): "empty" | "lines" | "long" | undefined {
  if (value === "") return "empty";
  if (!field.multiline && /[\r\n]/.test(value)) return "lines";
  if (bytes(value) > (field.multiline ? maxSecretText : maxSecretLine)) return "long";
}

// secretPage is the page a card links to, with the host it names, if url is
// one a card may open: http or https, with no user in it.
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

// secretChoice is what may be sent for request id: a value for every field it
// asks for and nothing it does not. No error repeats a value.
export function secretChoice(
  requests: readonly Request[],
  id: string,
  values: Readonly<Record<string, string>>,
): Record<string, string> {
  const request = requests.find((r) => r.id === id);
  if (!request || request.answer || request.kind.case !== "secret")
    throw new Error("This request has changed. Review it again.");
  const { fields } = request.kind.value;
  if (!fields.length || fields.some((f) => secretProblem(f, values[f.name] ?? "")))
    throw new Error("Fill in every field.");
  return Object.fromEntries(fields.map((f) => [f.name, values[f.name] ?? ""]));
}
