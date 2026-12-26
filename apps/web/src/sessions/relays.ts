import { formatNumber } from "../shared/format.ts";

export { MAX_RELAYS } from "@openvandra/keywire";

export function urlHost(value: string, port = false): string {
  const url = new URL(value);
  return port ? url.host : url.hostname;
}

export function validateRelay(
  value: string,
  urls: string[],
): "relay.invalid" | "relay.long" | "relay.duplicate" | undefined {
  if (new TextEncoder().encode(value).length > 120) return "relay.long";
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    return "relay.invalid";
  }
  if (!/^wss?:\/\//.test(value) || !url.hostname) return "relay.invalid";
  if (urls.some((saved) => new URL(saved).href === url.href)) return "relay.duplicate";
  return undefined;
}

// relayLink is the relay an add-relay link may offer: a wss URL with a host
// and no credentials, within the length a saved relay may have.
export function relayLink(value: string): string | undefined {
  if (!value.startsWith("wss://") || validateRelay(value, [])) return undefined;
  const url = new URL(value);
  return url.username || url.password ? undefined : url.href;
}

// sameRelay is whether two relay URLs name the same relay.
export function sameRelay(a: string, b: string): boolean {
  try {
    return new URL(a).href === new URL(b).href;
  } catch {
    return false;
  }
}

export function relayDuration(sinceMs: bigint, now = Date.now()): string {
  const seconds = Math.max(0, Math.floor((now - Number(sinceMs)) / 1000));
  if (seconds < 60) return `${formatNumber(seconds)} s`;
  if (seconds < 3600) return `${formatNumber(Math.floor(seconds / 60))} min`;
  if (seconds < 86400) return `${formatNumber(Math.floor(seconds / 3600))} h`;
  return `${formatNumber(Math.floor(seconds / 86400))} d`;
}

export function moveUp(urls: string[], index: number): string[] {
  return [
    ...urls.slice(0, index - 1),
    ...urls.slice(index, index + 1),
    ...urls.slice(index - 1, index),
    ...urls.slice(index + 1),
  ];
}

// relayLinks is how a Node is connected to the Network's relays: how many
// there are, how many it holds a session with, and the tone that says so.
export function relayLinks(
  relays: { urls: string[]; states: { url: string; connected: boolean }[] } | undefined,
  failed = false,
): { count: number; connected: number; tone: "success" | "destructive" | "neutral" } {
  const urls = relays?.urls ?? [];
  const connected = urls.filter((url) =>
    relays?.states.some((state) => state.connected && state.url === url),
  ).length;
  const tone =
    failed || (urls.length > 0 && connected === 0)
      ? "destructive"
      : connected > 0
        ? "success"
        : "neutral";
  return { count: urls.length, connected, tone };
}
