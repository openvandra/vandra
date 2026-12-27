export function networkNameError(name: string): string | undefined {
  if (!name) return "Enter a Network name.";
  if (new TextEncoder().encode(name).length > 64)
    return "Use at most 64 UTF-8 bytes for the Network name.";
  for (const character of name) {
    const code = character.codePointAt(0)!;
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f) || (code >= 0xd800 && code <= 0xdfff))
      return "Remove control characters from the Network name.";
  }
}
