import type { EndpointPolicy } from "./endpoint.ts";
import { lan } from "./nearby.ts";

function local(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/\.$/, "");
  if (host.startsWith("["))
    return /^\[(::1|f[cd][0-9a-f]{2}:[0-9a-f:]*|fe[89ab][0-9a-f]:[0-9a-f:]*)\]$/.test(host);
  return host === "localhost" || /^127(\.\d{1,3}){3}$/.test(host) || lan(host);
}

// Android allows plain HTTP for a whole package or not at all, so the app
// itself keeps it to addresses that are local as written. A name, .local ones
// included, may resolve to anywhere.
export function checkPlainHttp(url: URL, policy: EndpointPolicy): void {
  if (policy !== "android" || ["https:", "wss:"].includes(url.protocol) || local(url.hostname))
    return;
  throw new Error(
    `Use ${url.protocol === "ws:" ? "wss" : "https"}:// for this address. Without it, only this device and local IP addresses are allowed.`,
  );
}
