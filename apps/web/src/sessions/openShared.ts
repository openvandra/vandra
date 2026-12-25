import { create } from "@bufbuild/protobuf";
import { KeywireError, MAX_NAME_RECORDS } from "@openvandra/keywire";
import type { Remote } from "@openvandra/keywire/state";
import { addShared, type Shared, SharedSchema } from "@vandra/app";
import type { Device } from "../node/device.ts";
import { dialShare } from "./guestConnection.ts";
import { verifiedInvite } from "./guestModel.ts";

// A failed save on our Node retries with the accepted token in memory.
export class OpenSharedInvite {
  readonly view: ReturnType<typeof verifiedInvite>;
  #shared?: Shared;
  constructor(private readonly value: string) {
    this.view = verifiedInvite(value);
  }
  get accepted() {
    return this.#shared !== undefined;
  }
  async open(
    device: Device,
    ownNode: Pick<Remote, "command">,
    signal: AbortSignal,
  ): Promise<string> {
    signal.throwIfAborted();
    const { link, token, grant, id } = this.view;
    if (!this.#shared) {
      try {
        verifiedInvite(this.value);
      } catch {
        throw new KeywireError("refused");
      }
      const roster = device.roster;
      if (!roster) throw new Error("Network unavailable");
      // The Network's name, proven by its owner's records, names the guest.
      const nameRecords = roster.nameProof(device.keypair.publicKey, MAX_NAME_RECORDS);
      const conn = await dialShare(
        device,
        roster,
        link.reach!,
        link.invite,
        signal,
        link.inviteSeed,
      );
      try {
        const share = await conn.acceptInvite(link.invite, link.inviteSeed, {
          nameRecords,
          signal,
        });
        this.#shared = create(SharedSchema, { id: token.shareId, share, reach: link.reach, grant });
      } finally {
        conn.close();
      }
    }
    signal.throwIfAborted();
    await addShared(ownNode, this.#shared.share, this.#shared.reach!);
    signal.throwIfAborted();
    return id;
  }
}
