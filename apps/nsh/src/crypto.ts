import { generateKeypair, generateSealedKeypair, openKeypair } from "@openvandra/keywire";

const bytes = (hex: string) => Uint8Array.from(hex.match(/../g)!, (v) => Number.parseInt(v, 16));
const hex = (data: ArrayBuffer) =>
  Array.from(new Uint8Array(data), (v) => v.toString(16).padStart(2, "0")).join("");
const seed = bytes("77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a");
const pub = bytes("8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a");
const pkcs8 = new Uint8Array([...bytes("302e020100300506032b656e04220420"), ...seed]);
export function check(ok: boolean, message: string): asserts ok {
  if (!ok) throw new Error(message);
}
export const cryptoProbes: Record<string, () => Promise<void>> = {
  async random() {
    const a = crypto.getRandomValues(new Uint8Array(32));
    const b = crypto.getRandomValues(new Uint8Array(32));
    check(
      a.some((v, i) => v !== b[i]),
      "random samples repeated",
    );
  },
  async sha256() {
    check(
      hex(await crypto.subtle.digest("SHA-256", new TextEncoder().encode("abc"))) ===
        "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
      "digest mismatch",
    );
  },
  async hmac() {
    const key = await crypto.subtle.importKey(
      "raw",
      new Uint8Array(20).fill(11),
      { name: "HMAC", hash: "SHA-256" },
      false,
      ["sign"],
    );
    check(
      hex(await crypto.subtle.sign("HMAC", key, new TextEncoder().encode("Hi There"))) ===
        "b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7",
      "HMAC mismatch",
    );
  },
  async x25519GenerateExport() {
    const key = await crypto.subtle.generateKey({ name: "X25519" }, true, ["deriveBits"]);
    check("privateKey" in key, "expected keypair");
    check((await crypto.subtle.exportKey("raw", key.publicKey)).byteLength === 32, "public length");
    check(
      (await crypto.subtle.exportKey("pkcs8", key.privateKey)).byteLength === 48,
      "private length",
    );
  },
  async x25519ImportDerive() {
    const key = await crypto.subtle.importKey("pkcs8", pkcs8, { name: "X25519" }, false, [
      "deriveBits",
    ]);
    const peer = await crypto.subtle.importKey("raw", pub, { name: "X25519" }, false, []);
    check(
      (await crypto.subtle.deriveBits({ name: "X25519", public: peer }, key, 256)).byteLength ===
        32,
      "DH length",
    );
  },
  async aesGcm() {
    const key = await crypto.subtle.importKey("raw", new Uint8Array(32), "AES-GCM", false, [
      "encrypt",
      "decrypt",
    ]);
    const algorithm = {
      name: "AES-GCM",
      iv: new Uint8Array(12),
      additionalData: new Uint8Array([1]),
    };
    const cipher = await crypto.subtle.encrypt(algorithm, key, new Uint8Array([42]));
    check(
      new Uint8Array(await crypto.subtle.decrypt(algorithm, key, cipher))[0] === 42,
      "AES round trip",
    );
    new Uint8Array(cipher)[0] ^= 1;
    let rejected = false;
    try {
      await crypto.subtle.decrypt(algorithm, key, cipher);
    } catch {
      rejected = true;
    }
    check(rejected, "AES accepted tampering");
  },
  async aesUnwrapPkcs8() {
    const key = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, [
      "encrypt",
      "unwrapKey",
    ]);
    check("type" in key, "expected symmetric key");
    const algorithm = { name: "AES-GCM", iv: new Uint8Array(12) };
    const wrapped = await crypto.subtle.encrypt(algorithm, key, pkcs8);
    const opened = await crypto.subtle.unwrapKey(
      "pkcs8",
      wrapped,
      key,
      algorithm,
      { name: "X25519" },
      false,
      ["deriveBits"],
    );
    check(opened.extractable === false, "unwrapped private key is extractable");
  },
  async keywireKeypair() {
    const a = await generateKeypair();
    const b = await generateKeypair();
    const x = await a.privateKey.dh(b.publicKey);
    const y = await b.privateKey.dh(a.publicKey);
    check(
      x.every((v, i) => v === y[i]),
      "keywire DH mismatch",
    );
  },
  async sealedStorageBoundary() {
    const { sealed } = await generateSealedKeypair();
    let rejected = false;
    try {
      const encoded = JSON.stringify(sealed, (_, value) =>
        value instanceof Uint8Array ? { bytes: Array.from(value) } : value,
      );
      const restored = JSON.parse(encoded, (_, value) =>
        value && typeof value === "object" && Array.isArray(value.bytes)
          ? Uint8Array.from(value.bytes)
          : value,
      );
      await openKeypair(restored);
    } catch {
      rejected = true;
    }
    check(rejected, "revisit device persistence: JSON now preserves sealed keys");
  },
  async keywireSealed() {
    const { sealed } = await generateSealedKeypair();
    const key = await openKeypair(sealed);
    check(key.publicKey.length === 32, "sealed key round trip");
  },
};
