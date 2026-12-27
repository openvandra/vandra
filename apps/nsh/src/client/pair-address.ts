import type { PairTarget } from "@openvandra/keywire/nodekit";
import { type EndpointPolicy, validateEndpoint } from "./endpoint.ts";
import { readProbe } from "./node-probe.ts";
import { checkPlainHttp } from "./plain-http.ts";

export class PasswordRequired extends Error {
  constructor() {
    super("Enter this Node’s password.");
  }
}

// A typed address is probed only when submitted, never guessed from the device's network.
export async function addressTarget(
  input: string,
  policy: EndpointPolicy,
  password?: string,
): Promise<PairTarget & { passwordLoopback: boolean }> {
  if (password && new TextEncoder().encode(password).length > 128)
    throw new Error("Password exceeds 128 bytes.");
  const page = new URL(input.includes("://") ? input : `http://${input}`);
  if (!/^https?:$/.test(page.protocol) || page.pathname !== "/")
    throw new Error("Enter a Node address or a pairing link.");
  const url = validateEndpoint(`${page.href.replace(/^http/, "ws").replace(/\/$/, "")}/ws`, policy);
  checkPlainHttp(page, policy);
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 8000);
  try {
    const response = await fetch(new URL("vandra", page).href, {
      signal: controller.signal,
      redirect: "error",
    });
    if (!response.ok || !response.body) throw new Error("No Node answered at this address.");
    const reader = response.body.getReader();
    const chunks: Uint8Array[] = [];
    let size = 0;
    try {
      for (;;) {
        const next = await reader.read();
        if (next.done) break;
        size += next.value.length;
        if (size > 65536) throw new Error("Node discovery response exceeds the limit.");
        chunks.push(next.value);
      }
    } finally {
      await reader.cancel();
    }
    const bytes = new Uint8Array(size);
    let offset = 0;
    for (const chunk of chunks) {
      bytes.set(chunk, offset);
      offset += chunk.length;
    }
    const node = readProbe(JSON.parse(new TextDecoder().decode(bytes)))?.node;
    if (!node)
      throw new Error("This Node requires a pairing link. Get one from Network → Pair a device.");
    if (node.password && !password) throw new PasswordRequired();
    return {
      passwordLoopback: !!node.password && !!password && new URL(url).hostname === "127.0.0.1",
      network: node.network,
      node: node.key,
      url,
      data: new TextEncoder().encode(
        JSON.stringify({
          os: policy,
          ...(node.password && password ? { password } : {}),
        }),
      ),
    };
  } finally {
    clearTimeout(timer);
  }
}
