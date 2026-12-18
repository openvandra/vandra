import { create } from "@bufbuild/protobuf";
import { type Prompt, PromptClosingSchema, PromptOutcome } from "@vandra/app";

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

// openedBy says whether the device whose key is own won opening p.
export function openedBy(p: Prompt, own: string): boolean {
  const c = p.closed;
  return (
    !!c &&
    own !== "" &&
    c.outcome === PromptOutcome.ANSWERED &&
    c.action === "open" &&
    hex(c.by) === own
  );
}

// asRead is p as it reads at nowMs: past its expiry, expired, whether or
// not the Node has closed it yet, as the Node reads it.
export function asRead(p: Prompt, nowMs: number): Prompt {
  if (p.closed || Number(p.expiresMs) > nowMs) return p;
  return {
    ...p,
    closed: create(PromptClosingSchema, { outcome: PromptOutcome.EXPIRED, atMs: p.expiresMs }),
  };
}

// shownLink is the link a session's agent offers at nowMs: pending until
// it is closed or past its expiry; else the one this device won opening
// latest, until put away (hidden).
export function shownLink(
  prompts: readonly Prompt[],
  session: string,
  own: string,
  hidden: ReadonlySet<string>,
  nowMs: number,
) {
  const links = prompts
    .filter((p) => p.sessionId === session && p.kind.case === "link" && !hidden.has(p.id))
    .map((p) => asRead(p, nowMs));
  const won = links
    .filter((p) => openedBy(p, own))
    .reduce<Prompt | undefined>(
      (latest, p) => (latest && (latest.closed?.atMs ?? 0n) >= (p.closed?.atMs ?? 0n) ? latest : p),
      undefined,
    );
  return links.find((p) => !p.closed) ?? won;
}

// timeLeft says how long a prompt stays offered, as m:ss, 0:00 once past.
export function timeLeft(expiresMs: bigint, nowMs: number): string {
  const s = Math.max(0, Math.ceil((Number(expiresMs) - nowMs) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

// openable is url when it may be handed to the system to open: http or
// https only, and only to host, the host the person was shown (written as
// a browser writes it, by the Node), whatever the Node sent.
export function openable(url: string, host: string): string | undefined {
  try {
    const u = new URL(url);
    if (u.protocol !== "http:" && u.protocol !== "https:") return undefined;
    return u.host === host ? u.href : undefined;
  } catch {
    return undefined;
  }
}
