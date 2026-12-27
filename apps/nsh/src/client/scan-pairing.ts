import { pairingTarget } from "./invite.ts";

export async function scanPairing(scanner: {
  scan(): Promise<string | null>;
}): Promise<string | null> {
  const value = await scanner.scan();
  if (value === null) return null;
  if (new TextEncoder().encode(value).length > 16 * 1024)
    throw new Error("The QR code is too long. Paste a pairing link instead.");
  const link = value.trim();
  pairingTarget(link, "ios");
  return link;
}
