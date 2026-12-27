export function validateNetworkName(
  name: string,
): "network.nameRequired" | "network.nameLong" | "network.nameInvalid" | undefined {
  if (!name.length) return "network.nameRequired";
  const bytes = new TextEncoder().encode(name);
  if (bytes.length > 64) return "network.nameLong";
  if (new TextDecoder().decode(bytes) !== name) return "network.nameInvalid";
  for (const character of name) {
    const code = character.codePointAt(0)!;
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f)) return "network.nameInvalid";
  }
}
