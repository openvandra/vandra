import { Failure, type Remote } from "@openvandra/keywire/state";
import { API, type Prompt, PromptOutcome, query } from "@vandra/app";

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

// openedBy says whether the device whose key is own won opening p.
function openedBy(p: Prompt, own: string): boolean {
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
// Node closes it, whose clock decides its expiry; else the one this device
// won opening latest, until put away (hidden).
export function shownLink(
  prompts: readonly Prompt[],
  session: string,
  own: string,
  hidden: ReadonlySet<string>,
) {
  const links = prompts.filter(
    (p) => p.sessionId === session && p.kind.case === "link" && !hidden.has(p.id),
  );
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

// At zero, ask once. The device may be ahead of the Node. The list reads
// even an unswept expiry as closed and cannot itself grant navigation.
export async function stillOffered(
  client: Pick<Remote, "query">,
  sessionId: string,
  id: string,
  signal: AbortSignal,
): Promise<boolean> {
  const { prompts } = await query(
    { query: (name, data) => client.query(name, data, { signal }) },
    API.promptList,
    { sessionId },
  );
  return prompts.some(
    ({ prompt }) => prompt?.id === id && prompt.sessionId === sessionId && !prompt.closed,
  );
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

// A command response alone cannot authorize navigation. Only the Node's
// recorded winner can use the URL, even if another device answered first.
export function wonLink(prompt: Prompt, own: string): string | undefined {
  if (prompt.kind.case !== "link" || !openedBy(prompt, own)) return;
  const link = prompt.kind.value;
  return openable(link.url, link.host);
}

// The Node can refuse an answer before the mirror receives the closing row.
// A transport failure or a device countdown reaching zero says nothing final.
export function linkRefused(error: unknown): boolean {
  return error instanceof Failure && ["closed", "expired", "not_found"].includes(error.code);
}
