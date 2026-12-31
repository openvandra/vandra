// A continuation can carry a nested, escaped callback. Match the Node's
// decoding limit and reject deeper nesting.
function safeVerificationFields(raw: string): boolean {
  for (let depth = 0; depth < 4; depth++) {
    for (const field of raw.split(/[?#&;]/)) {
      const name = field.split("=", 1)[0]!.replace(/[_-]/g, "").toLowerCase();
      if (/^(?:(?:auth|authorization|device|user)?code|codeverifier)$/.test(name)) return false;
      if (/^(?:access|refresh|id|oauth|auth|bearer|session)?token$/.test(name)) return false;
      if (/^(?:clientsecret|apikey|password|passwd)$/.test(name)) return false;
    }
    if (!/%[\da-f]{2}/i.test(raw)) return true;
    raw = decodeURIComponent(raw);
  }
  return false;
}

export function providerAccountLink(
  raw: string,
  kind: "challenge" | "verification",
): URL | undefined {
  if (kind === "verification" && !raw.startsWith("https://accounts.google.com/")) return;
  if (!/^https:\/\//i.test(raw) || /[\s\\\p{Cc}\p{Cf}]/u.test(raw)) return;
  if (raw.length > 2048 || new TextEncoder().encode(raw).length > 2048) return;
  try {
    if (kind === "verification" && !safeVerificationFields(raw)) return;
    const link = new URL(raw);
    return link.username || link.password ? undefined : link;
  } catch {
    return undefined;
  }
}
