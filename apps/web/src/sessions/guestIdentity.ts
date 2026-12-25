import type { Keypair } from "@openvandra/keywire";
import type { Device } from "../node/device.ts";

export type GuestIdentity =
  | Pick<Device, "keypair" | "network" | "roster">
  | {
      keypair: Keypair;
      network?: never;
    };

export async function guestIdentityOptions(identity: GuestIdentity) {
  if (!identity.network) return { anonymous: true as const };
  const roster = identity.roster;
  if (!roster) throw new Error("Device needs its Network");
  return { guestNetwork: identity.network, roster };
}
