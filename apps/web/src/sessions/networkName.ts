export function validateNetworkName(
  name: string,
): "network.nameRequired" | "network.nameLong" | "network.nameInvalid" | undefined {
  if (name.length === 0) return "network.nameRequired";
  if (new TextEncoder().encode(name).length > 64) return "network.nameLong";
  if (!name.isWellFormed()) return "network.nameInvalid";
  for (const c of name) {
    const code = c.codePointAt(0)!;
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f)) return "network.nameInvalid";
  }
  return undefined;
}
