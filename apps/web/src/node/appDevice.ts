import { importKeypair } from "@openvandra/keywire";
import { KeptDevice } from "@openvandra/keywire/nodekit";
import { DOMAIN } from "@vandra/app";
import { deviceKey } from "../shared/shell.ts";
import { type Device, nodeURL } from "./device.ts";

function hex(value: unknown): Uint8Array<ArrayBuffer> {
  if (typeof value !== "string" || !/^[0-9a-f]{64}$/i.test(value)) {
    throw new Error("Invalid app device key");
  }
  return Uint8Array.from(value.match(/../g)!, (b) => Number.parseInt(b, 16));
}

export async function loadAppDevice(): Promise<Device | undefined> {
  const answer = await deviceKey();
  if (answer === undefined) return undefined;
  if (typeof answer !== "object" || answer === null) throw new Error("Invalid app device key");
  const fields = answer as Record<string, unknown>;
  const publicKey = hex(fields.public);
  const network = hex(fields.network);
  const node = hex(fields.node);
  const pkcs8 = fields.pkcs8;
  if (
    typeof pkcs8 !== "string" ||
    pkcs8.length === 0 ||
    pkcs8.length > 256 ||
    pkcs8.length % 4 !== 0 ||
    !/^[A-Za-z0-9+/]+={0,2}$/.test(pkcs8)
  ) {
    throw new Error("Invalid app device key");
  }
  const raw = atob(pkcs8);
  if (btoa(raw) !== pkcs8) throw new Error("Invalid app device key");
  const keypair = await importKeypair(
    Uint8Array.from(raw, (c) => c.charCodeAt(0)),
    publicKey,
  );
  if (!Array.isArray(fields.records) || fields.records.length > 2048)
    throw new Error("Invalid app device roster");
  const records = fields.records.map((record: unknown) => {
    if (typeof record !== "string" || record.length > 1368)
      throw new Error("Invalid app device roster");
    const raw = atob(record);
    if (btoa(raw) !== record) throw new Error("Invalid app device roster");
    return Uint8Array.from(raw, (c) => c.charCodeAt(0));
  });
  // The shell keeps the key; roster updates live for this page's lifetime.
  return KeptDevice.from(
    keypair,
    { network, node, url: nodeURL() },
    records,
    { saveRecords: async () => {}, clear: async () => {} },
    Date.now(),
    DOMAIN,
  );
}
