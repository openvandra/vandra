import { EXIT_NO_EXPIRY } from "@vandra/app";

// maxGrantDays is the longest a grant with an end may run.
export const maxGrantDays = 366;

// grantEnd is when a grant ends: "none" when it does not, undefined when
// not known (an older Node's status says nothing).
export function grantEnd(expiresMs: bigint): Date | "none" | undefined {
  if (expiresMs === EXIT_NO_EXPIRY) return "none";
  return expiresMs > 0n ? new Date(Number(expiresMs)) : undefined;
}

// expiryFrom is the end a lender chose: undefined for none, a time days
// from now, or null when days is not a whole 1 to maxGrantDays.
export function expiryFrom(
  days: string,
  none: boolean,
  now = Date.now(),
): bigint | undefined | null {
  if (none) return undefined;
  const n = Number(days);
  if (!days.trim() || !Number.isInteger(n) || n < 1 || n > maxGrantDays) return null;
  return BigInt(now + n * 86_400_000);
}
