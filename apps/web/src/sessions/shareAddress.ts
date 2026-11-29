import { decodeShareLink } from "@vandra/app";

// shareValue reads a share link pasted whole, as its fragment or bare, and
// returns the part after #/share/ when it decodes.
export function shareValue(input: string): string | undefined {
  const text = input.trim();
  const at = text.indexOf("#/share/");
  const value = at >= 0 ? text.slice(at + 8) : text;
  try {
    decodeShareLink(value);
    return value;
  } catch {
    return undefined;
  }
}

// ownShareUrl opens a share link on the guest's own Vandra, where its device
// is paired; the link stays in the fragment, which is never sent to a server.
export function ownShareUrl(address: string, value: string): string | undefined {
  const text = address.trim();
  let url: URL;
  try {
    url = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(text) ? text : `https://${text}`);
  } catch {
    return undefined;
  }
  if ((url.protocol !== "https:" && url.protocol !== "http:") || url.username || url.password)
    return undefined;
  return `${url.origin}${url.pathname.replace(/\/*$/, "/")}#/share/${value}`;
}

// sharePage is the page a share link opens on, ending in "/": this page's
// origin when it is HTTPS, or else the page a connected relay names, so a
// guest anywhere can open it.
export function sharePage(
  origin: string,
  relays: { url: string; connected: boolean; page: string }[],
): string {
  if (origin.startsWith("https:")) return `${origin}/`;
  for (const relay of relays) {
    if (!relay.connected || !relay.page.startsWith("https:")) continue;
    try {
      const url = new URL(relay.page);
      return `${url.origin}${url.pathname.replace(/\/*$/, "/")}`;
    } catch {
      // A malformed URL serves no page.
    }
  }
  return `${origin}/`;
}
