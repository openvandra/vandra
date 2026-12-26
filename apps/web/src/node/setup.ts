import { isKeywireError } from "@openvandra/keywire";
import { type DeviceStore, pairDevice, type StoredDevice } from "@openvandra/keywire/nodekit";
import { DOMAIN } from "@vandra/app";
import { linkOfHash } from "../sessions/route.ts";
import { t } from "../shared/messages.ts";
import { shellDeviceName } from "../shared/shell.ts";
import { loadAppDevice } from "./appDevice.ts";
import { browserName } from "./browserName.ts";
import { browserOS } from "./browserOS.ts";
import { clearDeviceCaches, type Device, deviceStore, loadDevice, nodeURL } from "./device.ts";
import { inHomeScreen, keepAddress, keepForHomeScreen } from "./homeScreen.ts";
import { type Invite, inviteOf, landing } from "./invite.ts";
import type { NearbyNode } from "./nearby.ts";
import { APP } from "./network.ts";
import { hasOIDCAttempt, redeemOIDC } from "./oidc.ts";
import { encodePairData } from "./pairData.ts";
import { forgetDevice } from "./roster.ts";

export type Phase =
  | { kind: "loading" }
  | { kind: "pairing"; code?: string }
  | { kind: "not-approved" }
  | { kind: "revoked" | "expired" }
  // refused: a knock this browser made was turned away; wrongPassword:
  // one with a password was; relay: the relay the pairing went by, to look
  // its Nodes up at; offered: the Node a link with no secret named, to
  // knock on only once the person chooses it.
  | {
      kind: "unpaired";
      error?: string;
      refused?: true;
      wrongPassword?: true;
      relay?: string;
      offered?: NearbyNode;
    }
  | { kind: "save-failed"; error: string; retry: () => Promise<Phase> }
  // load-failed: the device this browser keeps could not be read; it is
  // not taken for none, which would offer to pair over it.
  | { kind: "load-failed"; error: string }
  // home-screen: an invite opened in an iOS browser, kept for the Home
  // Screen app to pair with, unless the person pairs this browser.
  | { kind: "home-screen"; pairHere: () => Promise<Phase> }
  // handedOff: this device was just let in by a handoff, for a short time.
  | { kind: "ready"; device: Device; handedOff?: true };

let oidcSetup: Promise<Phase> | undefined;

// setUp uses the app identity, or the device this browser pairs with an invite.
export async function setUp(
  onPairing: (code?: string) => void,
  signal?: AbortSignal,
): Promise<Phase> {
  try {
    const device = await loadAppDevice();
    if (device) return openKnown(device);
  } catch (e) {
    return { kind: "unpaired", error: (e as Error).message };
  }
  const invite = inviteOf(linkOfHash(location.hash));
  const receipt = !invite && new URLSearchParams(location.search).get("oidc");
  if (receipt && location.protocol === "https:" && (oidcSetup || hasOIDCAttempt())) {
    // React can start setup twice in development. Both calls use the same receipt.
    oidcSetup ??= openOIDC(receipt, onPairing, signal).finally(() => {
      const page = new URL(location.href);
      page.searchParams.delete("oidc");
      history.replaceState(null, "", page);
      oidcSetup = undefined;
    });
    return oidcSetup;
  }
  const kept = await loadKept();
  const device = "device" in kept ? kept.device : undefined;
  if (invite && !invite.secret) return offerKnock(invite, device);
  if (invite) {
    const os = browserOS(platform(), navigator.userAgent);
    if (keepForHomeScreen(os, inHomeScreen(), invite)) {
      keepAddress();
      return { kind: "home-screen", pairHere: () => openInvite(invite, device, onPairing, signal) };
    }
    return openInvite(invite, device, onPairing, signal);
  }
  if ("error" in kept) return { kind: "load-failed", error: kept.error };
  if (!device) return { kind: "unpaired" };
  return openKnown(device);
}

// Opening the browser's storage can fail for a moment, as WebKit's does
// while an app comes back to the foreground: it is tried again before a
// failure is said.
const loadTries = 3;
const loadWaitMs = 500;

// loadKept is the device this browser keeps, undefined only where it keeps
// none, or why it could not be read. An invite pairs over a device that
// cannot be read: one that is lost for good is left behind so.
export async function loadKept(
  wait = (ms: number) => new Promise((r) => setTimeout(r, ms)),
): Promise<{ device: Device | undefined } | { error: string }> {
  for (let i = 1; ; i++) {
    try {
      return { device: await loadDevice() };
    } catch (e) {
      if (i === loadTries) return { error: (e as Error).message };
      await wait(loadWaitMs * i);
    }
  }
}

async function openOIDC(
  receipt: string,
  onPairing: (code?: string) => void,
  signal?: AbortSignal,
): Promise<Phase> {
  const known = await loadDevice().catch(() => undefined);
  const invite = await redeemOIDC(receipt, signal);
  if (invite) {
    if (known && (await memberOf(known, invite))) return { kind: "ready", device: known };
    return pairWith(invite, onPairing, signal, false);
  }
  return known ? openKnown(known) : { kind: "unpaired", error: t("pair.oidcFailed") };
}

// openInvite pairs with invite, or, where this browser's device is already
// let in there, opens it: scanning an invite again, or a Home Screen app
// opening at the address it was added with, does not pair another
// identity; a handoff opens with any Node of its Network, as the session
// is reached through it.
async function openInvite(
  invite: Invite,
  known: Device | undefined,
  onPairing: (code?: string) => void,
  signal?: AbortSignal,
): Promise<Phase> {
  history.replaceState(null, "", location.pathname + (landing(invite) ?? ""));
  if (known && (await memberOf(known, invite))) return { kind: "ready", device: known };
  return pairWith(invite, onPairing, signal);
}

// offerKnock is a link with no secret, which only says where a Node is:
// knocking on it would ask the people of its Network to let this browser
// in, which no link may do for the person. The Node is offered instead, to
// knock on once chosen; a device already let in there opens.
async function offerKnock(invite: Invite, known: Device | undefined): Promise<Phase> {
  history.replaceState(null, "", location.pathname);
  if (known && (await memberOf(known, invite))) return { kind: "ready", device: known };
  return { kind: "unpaired", offered: knockTarget(invite) };
}

// knockTarget is the Node a link with no secret names, named by its key,
// as the link gives no name.
function knockTarget(invite: Invite): NearbyNode {
  const key = Array.from(invite.node.subarray(0, 6), (b) => b.toString(16).padStart(2, "0"));
  return {
    network: invite.network,
    key: invite.node,
    name: key.join(""),
    ...(invite.relayNode && invite.relayURL
      ? { relay: invite.relayURL, id: invite.relayNode }
      : { url: invite.url ?? nodeURL() }),
  };
}

async function openKnown(device: Device): Promise<Phase> {
  try {
    const status = device.standing();
    if (status === "revoked") await forgetDevice(device);
    if (status !== "ok") return { kind: status };
    return { kind: "ready", device };
  } catch (e) {
    return { kind: "unpaired", error: (e as Error).message };
  }
}

// knock pairs this browser with a Node nearby, through the relay that has
// it or at its own address, without an invite: the person at the Node types the code shown,
// or, with the Node's password, it lets the browser in at once.
export async function knock(
  node: NearbyNode,
  onPairing: (code?: string) => void,
  password?: string,
  signal?: AbortSignal,
): Promise<Phase> {
  const target = {
    network: node.network,
    node: node.key,
    url: node.url,
    relayNode: node.id,
    relayURL: node.relay,
    reach: node.reach,
  };
  if (password) {
    const phase = await pairWith({ ...target, password }, () => {}, signal);
    return phase.kind === "unpaired" ? { kind: "unpaired", wrongPassword: true } : phase;
  }
  const phase = await pairWith(target, onPairing, signal);
  return phase.kind === "not-approved" ? { kind: "unpaired", refused: true } : phase;
}

// A Node to pair with: an invite's, or one to knock on, which has no
// secret but may have the code a person typed to find it.
type Target = Omit<Invite, "secret" | "inviteID"> & {
  secret?: Invite["secret"];
  relayNode?: Uint8Array<ArrayBuffer> | undefined;
  relayURL?: string | undefined;
  reach?: string | undefined;
  password?: string;
  evidence?: string;
};

async function pairWith(
  invite: Target,
  onPairing: (code?: string) => void,
  signal?: AbortSignal,
  showCode = !invite.handoff && !invite.password,
): Promise<Phase> {
  onPairing();
  let codeShown = false;
  let saveError: unknown;
  let pending: { device: StoredDevice; records: Uint8Array[] } | undefined;
  const save = async (device: StoredDevice, records: Uint8Array[]) => {
    await clearDeviceCaches();
    await deviceStore.save(device, records);
  };
  const store: DeviceStore = {
    ...deviceStore,
    async save(device, records) {
      try {
        await save(device, records);
      } catch (error) {
        saveError = error;
        pending = { device, records };
      }
    },
  };
  let device: Device;
  try {
    device = await pairDevice(
      {
        network: invite.network,
        node: invite.node,
        ...(invite.relayNode && invite.relayURL
          ? { relay: { url: invite.relayURL, node: invite.relayNode } }
          : { url: invite.url ?? nodeURL() }),
        ...(invite.secret && { secret: invite.secret }),
        data: encodePairData({
          os: browserOS(platform(), navigator.userAgent),
          ...(invite.password && { password: invite.password }),
          ...(invite.evidence && { admission: "oidc", evidence: invite.evidence }),
        }),
      },
      {
        domain: DOMAIN,
        app: APP,
        name: shellDeviceName() ?? browserName(navigator.userAgent),
        store,
        ...(signal && { signal }),
        ...(showCode && {
          onCode: (code: string) => {
            codeShown = true;
            onPairing(code);
          },
        }),
      },
    );
  } catch (error) {
    if (codeShown && isKeywireError(error, "refused")) return { kind: "not-approved" };
    return {
      kind: "unpaired",
      error: (error as Error).message,
      ...(invite.relayURL && { relay: invite.relayURL }),
    };
  }
  const ready = (): Phase => ({
    kind: "ready",
    device,
    ...(invite.handoff && { handedOff: true as const }),
  });
  const retry = async (): Promise<Phase> => {
    try {
      if (pending) await save(pending.device, pending.records);
      return ready();
    } catch (error) {
      return { kind: "save-failed", error: (error as Error).message, retry };
    }
  };
  return pending ? { kind: "save-failed", error: (saveError as Error).message, retry } : ready();
}

const platform = () =>
  (navigator as { userAgentData?: { platform?: string } }).userAgentData?.platform;

const equal = (a: Uint8Array, b: Uint8Array) =>
  a.length === b.length && a.every((byte, i) => byte === b[i]);

// memberOf is whether device is still admitted to the network and Node the
// invite names; a device of another network never lends its key.
async function memberOf(
  device: Device,
  invite: Pick<Invite, "network" | "node" | "handoff">,
): Promise<boolean> {
  if (!equal(device.network, invite.network)) return false;
  if (!invite.handoff && !equal(device.node, invite.node)) return false;
  try {
    return device.standing() === "ok";
  } catch {
    return false;
  }
}
