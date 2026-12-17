import { type Prompt, PromptOutcome } from "@vandra/app";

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

// shownLink is the link a session's agent offers now: pending until the
// Node closes it, whose clock decides its expiry; or one this device won
// opening, until put away (hidden).
export function shownLink(
  prompts: readonly Prompt[],
  session: string,
  own: string,
  hidden: ReadonlySet<string>,
) {
  return prompts.find(
    (p) =>
      p.sessionId === session &&
      p.kind.case === "link" &&
      !hidden.has(p.id) &&
      (!p.closed || openedBy(p, own)),
  );
}

// timeLeft says how long a prompt stays offered, as m:ss, 0:00 once past.
export function timeLeft(expiresMs: bigint, nowMs: number): string {
  const s = Math.max(0, Math.ceil((Number(expiresMs) - nowMs) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

// openable is url when it may be handed to the system to open: http or
// https only, whatever the Node sent.
export function openable(url: string): string | undefined {
  try {
    const u = new URL(url);
    return u.protocol === "http:" || u.protocol === "https:" ? u.href : undefined;
  } catch {
    return undefined;
  }
}
