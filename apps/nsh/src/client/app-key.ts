import type { StoredDevice } from "@openvandra/keywire/nodekit";

import { IDENTITY_BYTES } from "./identity-limits.ts";

function hex(value: unknown): Uint8Array<ArrayBuffer> {
  if (typeof value !== "string" || !/^[0-9a-f]{64}$/i.test(value))
    throw new Error("Invalid native app key");
  return Uint8Array.from(value.match(/../g)!, (byte) => Number.parseInt(byte, 16));
}

function base64(value: unknown): Uint8Array<ArrayBuffer> {
  if (typeof value !== "string") throw new Error("Invalid native app key encoding");
  const raw = atob(value);
  if (btoa(raw) !== value) throw new Error("Invalid native app key encoding");
  return Uint8Array.from(raw, (c) => c.charCodeAt(0));
}

export function parseAppKey(
  text: string,
  desktop = false,
): { device: StoredDevice; records: Uint8Array[] } {
  if (text.length > IDENTITY_BYTES) throw new Error("Native app key exceeds limit");
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error("Invalid native app key response");
  }
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed))
    throw new Error("Invalid native app key");
  const data = parsed as Record<string, unknown>;
  if (typeof data.url !== "string") throw new Error("Invalid native app key");
  const endpoint = new URL(data.url);
  if (
    endpoint.protocol !== "http:" ||
    endpoint.hostname !== "127.0.0.1" ||
    !endpoint.port ||
    (!desktop && endpoint.port === "7878") ||
    endpoint.username ||
    endpoint.password
  )
    throw new Error("Native Node endpoint is outside this app's Network");
  const key = base64(data.pkcs8);
  const prefix = [
    0x30, 0x2e, 0x02, 0x01, 0, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x04, 0x22, 0x04, 0x20,
  ];
  try {
    if (key.length !== 48 || !prefix.every((byte, i) => key[i] === byte))
      throw new Error("Unsupported native app key format");
    if (!Array.isArray(data.records)) throw new Error("Invalid native app roster encoding");
    const records = data.records.map((record: unknown) => base64(record));
    return {
      device: {
        sealed: { kind: "raw-v1", privateKey: key.slice(16), publicKey: hex(data.public) },
        network: hex(data.network),
        node: hex(data.node),
        url: `ws://${endpoint.host}/ws`,
      },
      records,
    };
  } finally {
    key.fill(0);
  }
}
