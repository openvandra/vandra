import { shellPairing } from "../shared/shell.ts";
import type { Invite } from "./invite.ts";

const pendingKey = "vandra.oidc-pairing";
const token = /^[A-Za-z0-9_-]{43}$/;
const prefix = "/auth/oidc";

type Provider = { id: string; name: string };
export type OIDCTarget = { origin: string; providers: Provider[] };

function isProvider(value: unknown): value is Provider {
  return (
    !!value &&
    typeof value === "object" &&
    "id" in value &&
    typeof value.id === "string" &&
    /^[a-z][a-z0-9]{0,23}$/.test(value.id) &&
    "name" in value &&
    typeof value.name === "string" &&
    value.name.length > 0 &&
    value.name.length <= 100
  );
}

export function readOIDCProviders(value: unknown): Provider[] | undefined {
  if (!Array.isArray(value)) return;
  const providers = value.slice(0, 8).filter(isProvider);
  if (providers.length) return providers;
}

export async function oidcTarget(
  page: string,
  signal?: AbortSignal,
): Promise<OIDCTarget | undefined> {
  try {
    const site = new URL(page);
    if (site.protocol !== "https:" || site.username || site.password || shellPairing()) return;
    const response = await fetch(new URL(`${prefix}/providers`, site), {
      credentials: "omit",
      redirect: "error",
      ...(signal && { signal }),
    });
    if (!response.ok || !response.headers.get("Content-Type")?.startsWith("application/json"))
      return;
    const providers = readOIDCProviders(await response.json());
    if (providers) return { origin: site.origin, providers };
  } catch {
    /* Pairing by link or code remains available. */
  }
}

export function hasOIDCAttempt(): boolean {
  try {
    return sessionStorage.getItem(pendingKey) !== null;
  } catch {
    return false;
  }
}

function base64url(bytes: Uint8Array): string {
  return btoa(String.fromCharCode(...bytes))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
}

export async function startOIDC(target: OIDCTarget, provider: string): Promise<void> {
  const verifier = base64url(crypto.getRandomValues(new Uint8Array(32)));
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
  const start = new URL(`${prefix}/${provider}/start`, target.origin);
  start.searchParams.set("client", location.origin);
  start.searchParams.set("challenge", base64url(new Uint8Array(digest)));
  sessionStorage.setItem(pendingKey, JSON.stringify({ node: target.origin, verifier }));
  location.assign(start);
}

export async function redeemOIDC(
  receipt: string,
  signal?: AbortSignal,
): Promise<(Pick<Invite, "network" | "node" | "url"> & { evidence: string }) | undefined> {
  try {
    const raw = sessionStorage.getItem(pendingKey);
    sessionStorage.removeItem(pendingKey);
    if (!raw || !token.test(receipt)) return;
    const { node, verifier } = JSON.parse(raw);
    if (typeof node !== "string" || typeof verifier !== "string" || !token.test(verifier)) return;
    const site = new URL(node);
    if (site.protocol !== "https:" || site.origin !== node) return;
    const endpoint = new URL(`${prefix}/redeem`, site);
    endpoint.searchParams.set("receipt", receipt);
    const response = await fetch(endpoint, {
      method: "POST",
      body: verifier,
      credentials: "omit",
      redirect: "error",
      ...(signal && { signal }),
    });
    if (!response.ok) return;
    const evidence: unknown = await response.json();
    const network = response.headers.get("Vandra-Network");
    const nodeKey = response.headers.get("Vandra-Node");
    if (
      typeof evidence !== "string" ||
      !token.test(evidence) ||
      !network ||
      !nodeKey ||
      !/^[a-f0-9]{64}$/.test(network) ||
      !/^[a-f0-9]{64}$/.test(nodeKey)
    )
      return;
    const bytes = (hex: string) =>
      Uint8Array.from({ length: 32 }, (_, i) => Number.parseInt(hex.slice(i * 2, i * 2 + 2), 16));
    return {
      network: bytes(network),
      node: bytes(nodeKey),
      url: `${node.replace(/^https:/, "wss:")}/ws`,
      evidence: btoa(evidence),
    };
  } catch {
    // The sign-in can be restarted from the unpaired page.
  }
}
