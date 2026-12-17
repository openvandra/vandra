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
// Node closes it, whose clock decides its expiry; else one this device won
// opening, until put away (hidden).
export function shownLink(
  prompts: readonly Prompt[],
  session: string,
  own: string,
  hidden: ReadonlySet<string>,
) {
  const links = prompts.filter(
    (p) => p.sessionId === session && p.kind.case === "link" && !hidden.has(p.id),
  );
  return links.find((p) => !p.closed) ?? links.find((p) => openedBy(p, own));
}

// timeLeft says how long a prompt stays offered, as m:ss, 0:00 once past.
export function timeLeft(expiresMs: bigint, nowMs: number): string {
  const s = Math.max(0, Math.ceil((Number(expiresMs) - nowMs) / 1000));
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

// openable is url when it may be handed to the system to open: http or
// https only, and only to host, the host the person was shown, whatever
// the Node sent.
export function openable(url: string, host: string): string | undefined {
  try {
    const u = new URL(url);
    if (u.protocol !== "http:" && u.protocol !== "https:") return undefined;
    const port = u.port || (u.protocol === "https:" ? "443" : "80");
    const names = [u.host, `${u.hostname}:${port}`, u.hostname.replace(/^\[(.*)\]$/, "$1")];
    return names.includes(host) ? u.href : undefined;
  } catch {
    return undefined;
  }
}
