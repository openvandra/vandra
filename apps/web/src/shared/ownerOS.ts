import type { Owner } from "@openvandra/keywire";

// ownerOS reads the system a Node's owner record names. Records are JSON
// ({"os":…}); a Node not yet updated still writes the bare name.
export function ownerOS(owner: Pick<Owner, "meta">): string {
  const text = new TextDecoder().decode(owner.meta).trim();
  if (!text.startsWith("{")) return text;
  try {
    const os = (JSON.parse(text) as { os?: unknown }).os;
    return typeof os === "string" ? os : "";
  } catch {
    return "";
  }
}
