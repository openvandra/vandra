import { type LookupOptions, normalizeReach, reach } from "@openvandra/keywire/discovery";
import type { PairTarget } from "@openvandra/keywire/nodekit";
import { type EndpointPolicy, validateEndpoint } from "./endpoint.ts";
import { PasswordRequired } from "./pair-address.ts";
import { checkPlainHttp } from "./plain-http.ts";

export async function reachTarget(
  relay: string,
  code: string,
  policy: EndpointPolicy,
  password?: string,
  options?: LookupOptions,
): Promise<PairTarget> {
  const url = validateEndpoint(relay.trim(), policy);
  checkPlainHttp(new URL(url), policy);
  const normalized = normalizeReach(code);
  if (!normalized) throw new Error("Enter a valid relay code.");
  if (password && new TextEncoder().encode(password).length > 128)
    throw new Error("Password exceeds 128 bytes.");
  const controller = new AbortController();
  const abort = () => controller.abort();
  options?.signal?.addEventListener("abort", abort, { once: true });
  if (options?.signal?.aborted) controller.abort();
  const timer = setTimeout(abort, 8000);
  try {
    const node = await reach(url, normalized, { ...options, signal: controller.signal });
    if (!node) throw new Error("No Node was found for this code at this relay.");
    let required = false;
    try {
      required = JSON.parse(new TextDecoder().decode(node.info))?.password === true;
    } catch {
      // Older Nodes may publish no discovery metadata.
    }
    if (required && !password) throw new PasswordRequired();
    return {
      network: new Uint8Array(node.network),
      node: new Uint8Array(node.key),
      relay: { url, node: new Uint8Array(node.node) },
      data: new TextEncoder().encode(
        JSON.stringify({
          os: policy,
          ...(required && password ? { password } : {}),
        }),
      ),
    };
  } finally {
    clearTimeout(timer);
    options?.signal?.removeEventListener("abort", abort);
  }
}
