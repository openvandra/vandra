import type { DeviceStore } from "@openvandra/keywire/nodekit";
import type { Drafts } from "./drafts.ts";
import type { Outbox } from "./outbox.ts";

// forgetPairing deletes a pairing, and only then what was written under it:
// when it fails, the pairing is kept with all of that. Words that cannot be
// deleted do not keep the pairing; no other Network shows them.
export async function forgetPairing(
  store: Pick<DeviceStore, "clear">,
  outbox: Pick<Outbox, "clear"> | undefined,
  drafts: Pick<Drafts, "clear">,
): Promise<void> {
  await store.clear();
  for (const [what, held] of [
    ["messages", outbox],
    ["drafts", drafts],
  ] as const)
    try {
      await held?.clear();
    } catch {
      console.warn(`A forgotten Network's unsent ${what} could not be deleted from this device.`);
    }
}
