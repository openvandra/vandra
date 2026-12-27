import type { Device } from "@vandra/app";

export function deviceExpiry(
  device: Device,
  now: number,
):
  | { kind: "temporary"; minutes: number; hours?: number }
  | { kind: "expires"; at: number }
  | undefined {
  const at = Number(device.expiresMs);
  if (!at) return undefined;
  if (device.temporary) {
    const remaining = Math.max(0, at - now);
    const hours = Math.floor(remaining / 3600000);
    return {
      kind: "temporary",
      minutes: Math.max(1, Math.ceil(remaining / 60000)),
      ...(hours ? { hours } : {}),
    };
  }
  if (at - now < 7 * 24 * 3600000) return { kind: "expires", at };
  return undefined;
}
