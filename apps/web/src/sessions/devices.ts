import { type Device, parseTwin } from "@vandra/app";

// byDevice keeps the app first, then devices in pairing order with stable ties.
export function byDevice(devices: Device[]): Device[] {
  return [...devices].sort(
    (a, b) =>
      Number(b.app) - Number(a.app) ||
      (a.pairedMs < b.pairedMs ? -1 : a.pairedMs > b.pairedMs ? 1 : a.key.localeCompare(b.key)),
  );
}

// DeviceKind is what a paired device is: the desktop app of a Node, a
// phone (its browser or the phone app), or a browser elsewhere.
export type DeviceKind = "node" | "phone" | "browser";

export function deviceKind(device: Pick<Device, "app" | "os">): DeviceKind {
  if (device.app) return "node";
  return device.os === "ios" || device.os === "android" ? "phone" : "browser";
}

// deviceName is a name as the Node takes one: trimmed, 1 to 64 bytes of
// text; undefined if it is not one.
export function deviceName(typed: string): string | undefined {
  const name = typed.trim();
  return name &&
    new TextEncoder().encode(name).length <= 64 &&
    // biome-ignore lint/suspicious/noControlCharactersInRegex: they are what it rejects
    !/[\u0000-\u001f\u007f-\u009f]/.test(name)
    ? name
    : undefined;
}

function parseLink(link: string): URL | undefined {
  try {
    return new URL(link);
  } catch {
    return undefined;
  }
}

function localHttp(link: string): boolean {
  const url = parseLink(link);
  if (url?.protocol !== "http:") return false;
  const host = url.hostname;
  if (host.startsWith("[")) {
    const prefix = Number.parseInt(host.slice(1, host.indexOf(":")), 16);
    return (prefix & 0xfe00) === 0xfc00 || (prefix & 0xffc0) === 0xfe80;
  }
  if (!/^\d+\.\d+\.\d+\.\d+$/.test(host)) return false;
  const parts = host.split(".");
  const a = Number(parts[0]);
  const b = Number(parts[1]);
  return (
    a === 10 ||
    (a === 172 && b >= 16 && b <= 31) ||
    (a === 192 && b === 168) ||
    (a === 169 && b === 254)
  );
}

// blocked says whether link's page could not reach its Node: an HTTPS
// page, as the official web app's, may not dial a Node at plain HTTP.
function blocked(link: string): boolean {
  try {
    const { link: read, page } = parseTwin(link);
    return (
      page.startsWith("https:") && read.kind === "invite" && !!read.invite.at?.startsWith("http:")
    );
  } catch {
    return false;
  }
}

// scannable prefers HTTPS, then HTTP on a stable .local name, then a private
// or link-local address; loopback links work only on this machine.
export const scannable = (links: string[]): string | undefined =>
  links.find((link) => parseLink(link)?.protocol === "https:" && !blocked(link)) ??
  links.find((link) => {
    const url = parseLink(link);
    return url?.protocol === "http:" && url.hostname.endsWith(".local");
  }) ??
  links.find(localHttp);

function groupLinks(links: string[], primary: (link: string, index: number) => boolean) {
  const groups = { primary: [] as number[], folded: [] as number[] };
  links.forEach((link, index) => {
    groups[primary(link, index) ? "primary" : "folded"].push(index);
  });
  return groups;
}

// lanUrls keeps .local names and the first private address in view.
export function lanUrls(urls: string[]) {
  const firstPrivate = urls.findIndex(localHttp);
  return groupLinks(
    urls,
    (url, index) => index === firstPrivate || parseLink(url)?.hostname.endsWith(".local") === true,
  );
}

function localOnly(host: string): boolean {
  host = host.replace(/\.$/, "");
  return (
    host === "localhost" ||
    host.endsWith(".localhost") ||
    host === "0.0.0.0" ||
    host === "[::]" ||
    host === "[::1]" ||
    /^127(?:\.\d+){3}$/.test(host) ||
    /^\[::ffff:(?:7f[0-9a-f]{2}:[0-9a-f]+|0:0)\]$/.test(host)
  );
}

function usableByPhone(link: string): boolean {
  const url = parseLink(link);
  if (!url || (url.protocol !== "https:" && url.protocol !== "http:") || localOnly(url.hostname))
    return false;
  try {
    const { link: read } = parseTwin(link);
    if (read.kind !== "invite") return true;
    const target = read.invite.at ?? read.invite.via;
    if (!target) return true;
    const endpoint = parseLink(target);
    return !!endpoint && !localOnly(endpoint.hostname);
  } catch {
    return true;
  }
}

// phoneLinks are an invite's links another device could open, the one
// scannable picks first: HTTPS, public names, .local and network addresses.
export function phoneLinks(links: string[]): string[] {
  const usable = links.filter(usableByPhone);
  const first = scannable(usable);
  return first ? [first, ...usable.filter((link) => link !== first)] : usable;
}

// sameOrigin is the phone link on the page's own origin, when this page
// is one a phone reaches too, such as a relay's: a phone that scans it
// goes the way this device came.
export function sameOrigin(links: string[], origin: string): string | undefined {
  return links.find((link) => parseLink(link)?.origin === origin);
}

// linkHost names a link by its host, as a choice among an invite's links.
export const linkHost = (link: string): string => parseLink(link)?.hostname ?? link;
