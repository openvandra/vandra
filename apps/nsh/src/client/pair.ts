import { openKeypair, pair, pairRelay } from "@openvandra/keywire";
import {
  type DeviceStore,
  KeptDevice,
  type PairDeviceOptions,
  type PairTarget,
  type StoredDevice,
} from "@openvandra/keywire/nodekit";
import { withPasswordSocket } from "./password-socket.ts";

// RFC 8410's X25519 PKCS#8 prefix; reject unexpected encodings before taking
// the private bytes. They are persisted only by the caller's DeviceStore.
const PREFIX = new Uint8Array([
  0x30, 0x2e, 0x02, 0x01, 0, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x04, 0x22, 0x04, 0x20,
]);

export async function generateIdentity(): Promise<StoredDevice["sealed"]> {
  const keys = await crypto.subtle.generateKey({ name: "X25519" }, true, ["deriveBits"]);
  if (!("privateKey" in keys)) throw new Error("Expected an X25519 keypair");
  const pkcs8 = new Uint8Array(await crypto.subtle.exportKey("pkcs8", keys.privateKey));
  try {
    if (pkcs8.length !== 48 || !PREFIX.every((byte, i) => pkcs8[i] === byte))
      throw new Error("Unsupported X25519 identity encoding");
    return {
      kind: "raw-v1",
      privateKey: pkcs8.slice(16),
      publicKey: new Uint8Array(await crypto.subtle.exportKey("raw", keys.publicKey)),
    };
  } finally {
    pkcs8.fill(0);
  }
}

export async function pairIdentity(
  target: PairTarget,
  options: Pick<PairDeviceOptions, "app" | "domain" | "name" | "signal" | "onCode"> & {
    store: DeviceStore;
    passwordLoopback?: boolean;
  },
): Promise<KeptDevice> {
  if ((target.url === undefined) === (target.relay === undefined))
    throw new Error("Pairing needs exactly one Node or relay address.");
  const kept = await options.store.load();
  if (options.signal?.aborted) throw new Error("Pairing cancelled");
  const same = (a: Uint8Array, b: Uint8Array) =>
    a.length === b.length && a.every((byte, i) => byte === b[i]);
  if (kept && (!same(kept.device.network, target.network) || !same(kept.device.node, target.node)))
    throw new Error(
      "A pairing identity is already saved for another Node. Forget it before pairing elsewhere.",
    );
  if (kept?.records.length)
    return KeptDevice.of(kept.device, kept.records, options.store, Date.now(), options.domain);
  const sealed = kept?.device.sealed ?? (await generateIdentity());
  const device: StoredDevice = {
    sealed,
    network: target.network,
    node: target.node,
    url: target.url ?? "",
  };
  // Persist before admission: even a lost reply or failed roster save must not
  // cause a retry (including after restart) to generate a second device key.
  if (options.signal?.aborted) throw new Error("Pairing cancelled");
  await options.store.save(device, []);
  if (options.signal?.aborted) throw new Error("Pairing cancelled");
  const pairOptions = {
    ...options,
    network: target.network,
    remote: target.node,
    secret: target.secret,
    data: target.data,
    keypair: await openKeypair(sealed),
  };
  const result = target.relay
    ? await pairRelay(target.relay.url, target.relay.node, pairOptions)
    : await (options.passwordLoopback
        ? withPasswordSocket(target.url!, () => pair(target.url!, pairOptions))
        : pair(target.url!, pairOptions));
  try {
    await options.store.save(device, result.records);
  } catch {
    throw new Error(
      "The Node admitted this device, but its roster could not be saved. Retry with a fresh pairing link to reuse the saved device identity, or revoke this device in the existing client before forgetting it.",
    );
  }
  return KeptDevice.of(device, result.records, options.store, Date.now(), options.domain);
}
