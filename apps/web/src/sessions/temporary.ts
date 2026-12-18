import type { Device } from "@vandra/app";

// timeLeft words how long a temporary device has until expiresMs, as the
// Node set it: whole hours down to an hour, then minutes; never "0".
export function timeLeft(expiresMs: bigint, now: number): string {
  const ms = Math.max(0, Number(expiresMs) - now);
  const hours = Math.floor(ms / 3_600_000);
  if (hours >= 1) return `${hours} h`;
  return `${Math.max(1, Math.ceil(ms / 60_000))} min`;
}

// countdown is a code's time left as m:ss.
export function countdown(expiresMs: bigint, now: number): string {
  const s = Math.max(0, Math.ceil((Number(expiresMs) - now) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

// ownTemporary is this device's row while the Node lists it as temporary
// and its grant has not run out.
export function ownTemporary(devices: Device[], ownKey: string, now: number): Device | undefined {
  const own = devices.find((d) => d.key === ownKey);
  return own?.temporary && Number(own.expiresMs) > now ? own : undefined;
}

// pairedForGood says whether the Node lists this device as paired for
// good: not until its row is there.
export function pairedForGood(devices: Device[], ownKey: string): boolean {
  const own = devices.find((d) => d.key === ownKey);
  return !!own && !own.temporary;
}

// handedOffBy is the device that used the handoff id, once the Node says so.
export function handedOffBy(devices: Device[], id: string | undefined): Device | undefined {
  return id ? devices.find((d) => d.handoff === id) : undefined;
}

// lapseWarning bounds how near a paired device's lapse must be before its
// row says when: until then it renews itself whenever it connects.
const lapseWarning = 7 * 24 * 3_600_000;

// lapsing says whether a device that is not temporary will lapse soon,
// for having stayed away.
export function lapsing(d: Device, now: number): boolean {
  return !d.temporary && d.expiresMs !== 0n && Number(d.expiresMs) - now < lapseWarning;
}
