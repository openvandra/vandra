import { fromBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, command } from "./api.ts";
import { TokenLevel } from "./gen/vandra/app/v1/api_options_pb.ts";
import { type Token, TokenSchema, type TokenScope } from "./gen/vandra/app/v1/tokens_pb.ts";

// A personal access token, as tokens.proto describes it: "vandra_", 54
// base62 digits of 40 random bytes (an 8-byte id, then the secret), and 6
// base62 digits of the CRC-32 of all before them. The device makes it and
// sends the Node only its SHA-256.
const PREFIX = "vandra_";
const ID_BYTES = 8;
const BYTES = 40;
const BODY = 54;
const CHECK = 6;
const DIGITS = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz";

export const TOKENS = "tokens";
export const decodeToken = (data: Uint8Array): Token => fromBinary(TokenSchema, data);
export { TokenSchema, TokenScopeSchema } from "./gen/vandra/app/v1/tokens_pb.ts";
export { type Token, TokenLevel, type TokenScope };

// MAX_TOKEN_DAYS is the longest a token may last: the Node refuses more
// than a year.
export const MAX_TOKEN_DAYS = 365;

function base62(bytes: Uint8Array, digits: number): string {
  let v = 0n;
  for (const b of bytes) v = (v << 8n) | BigInt(b);
  let out = "";
  for (let i = 0; i < digits; i++) {
    out = DIGITS[Number(v % 62n)] + out;
    v /= 62n;
  }
  return out;
}

const crcTable = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

function crc32(s: string): Uint8Array {
  let c = 0xffffffff;
  for (const b of new TextEncoder().encode(s)) c = crcTable[(c ^ b) & 0xff]! ^ (c >>> 8);
  c = (c ^ 0xffffffff) >>> 0;
  return new Uint8Array([c >>> 24, (c >>> 16) & 0xff, (c >>> 8) & 0xff, c & 0xff]);
}

// formatToken is the token of raw, its 40 bytes.
export function formatToken(raw: Uint8Array): string {
  if (raw.length !== BYTES) throw new Error("a token is 40 bytes");
  const body = PREFIX + base62(raw, BODY);
  return body + base62(crc32(body), CHECK);
}

const hex = (b: Uint8Array) => Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");

// newToken draws a token, and answers it with the id and hash the Node
// keeps it by.
export async function newToken(): Promise<{ token: string; id: string; hash: Uint8Array }> {
  const raw = crypto.getRandomValues(new Uint8Array(BYTES));
  const token = formatToken(raw);
  const hash = new Uint8Array(
    await crypto.subtle.digest("SHA-256", new TextEncoder().encode(token)),
  );
  return { token, id: hex(raw.subarray(0, ID_BYTES)), hash };
}

// createToken makes a token on the Node client reaches, and answers it,
// to be shown once, with what the Node keeps of it.
export async function createToken(
  client: Pick<Remote, "command">,
  init: { name: string; scope: TokenScope; level: TokenLevel; expiresMs: bigint },
): Promise<{ token: string; kept: Token }> {
  const { token, id, hash } = await newToken();
  const kept = await command(client, API.tokenCreate, { ...init, id, hash });
  return { token, kept };
}

export async function revokeToken(client: Pick<Remote, "command">, id: string): Promise<void> {
  await command(client, API.tokenRevoke, { id });
}
