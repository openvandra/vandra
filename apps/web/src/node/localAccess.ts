// LocalAccess is whether the browser lets this page reach this computer
// and its local network, as Chrome's Local Network Access permission says:
// unknown where the browser has no such permission to ask about.
export type LocalAccess = "granted" | "prompt" | "denied" | "unknown";

// The permission's names, newest first: Chrome has split it, and this
// computer is "loopback-network"; older versions know only the one name.
const thisComputer = ["loopback-network", "local-network-access"];

// localNetwork is the permission to reach other computers on the local
// network: only by its new name, as only the Chrome that has it lets a
// page dial them over a plain WebSocket.
export const localNetwork = ["local-network"];

// localAccess asks the browser, without prompting, whether this page may
// reach what names, by default this computer; status is called again with
// each change.
export async function localAccess(
  permissions: Pick<Permissions, "query"> | undefined,
  status: (access: LocalAccess) => void,
  names = thisComputer,
): Promise<() => void> {
  for (const name of names) {
    let result: PermissionStatus;
    try {
      result = await permissions!.query({ name: name as PermissionName });
    } catch {
      continue;
    }
    const tell = () => status(result.state);
    tell();
    result.addEventListener("change", tell);
    return () => result.removeEventListener("change", tell);
  }
  status("unknown");
  return () => {};
}

// accessNow is whether the browser lets this page reach what names, now.
export async function accessNow(
  permissions: Pick<Permissions, "query"> | undefined,
  names: string[],
): Promise<LocalAccess> {
  let access: LocalAccess = "unknown";
  (await localAccess(permissions, (a) => (access = a), names))();
  return access;
}

// FindHere is how the page finds this computer's Node: it asks at once;
// offers to ask, as the browser may first ask the person; says the
// browser blocks it; or, where the page may not reach it, shows nothing.
export type FindHere = "ask" | "offer" | "blocked" | "none";

// findHere is how a page finds this computer's Node: on its own page, or
// once the browser lets it, at once; where the browser would prompt or
// cannot say, on the person's word.
export function findHere(own: boolean, reaches: boolean, access: LocalAccess): FindHere {
  if (own) return "ask";
  if (!reaches) return "none";
  return byAccess[access];
}

const byAccess: Record<LocalAccess, FindHere> = {
  granted: "ask",
  prompt: "offer",
  unknown: "offer",
  denied: "blocked",
};
