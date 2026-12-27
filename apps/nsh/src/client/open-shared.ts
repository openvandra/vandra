import { create, toBinary } from "@bufbuild/protobuf";
import { KeywireError, MAX_NAME_RECORDS } from "@openvandra/keywire";
import type { KeptDevice } from "@openvandra/keywire/nodekit";
import type { Remote } from "@openvandra/keywire/state";
import { AddSharedSchema, API, addShared, type Shared, SharedSchema } from "@vandra/app";
import { verifiedInvite } from "../../../web/src/sessions/guestModel.ts";
import { dialShare } from "./guest-connection.ts";
import { nameOf } from "./interface.ts";
import { commandWithin, withSignal } from "./timeout.ts";
import { guardFor } from "./write-guard.ts";

// A failed save on our Node retries with the accepted token in memory.
export class OpenSharedInvite {
  readonly view: ReturnType<typeof verifiedInvite>;
  #shared?: Shared;
  constructor(private readonly value: string) {
    if (value.length > 16384) throw new Error("Share links are limited to 16 KiB.");
    this.view = verifiedInvite(value);
  }
  get accepted() {
    return this.#shared !== undefined;
  }
  // Encodes the same AddShared fields that addShared sends so WriteGuard
  // validates every populated field before redeeming the remote invite.
  preflightPayload(): Uint8Array {
    return toBinary(
      AddSharedSchema,
      create(AddSharedSchema, {
        share: new Uint8Array([1]),
        reach: this.view.link.reach,
      }),
    );
  }
  async open(
    device: KeptDevice,
    ownNode: Pick<Remote, "command">,
    signal: AbortSignal,
  ): Promise<string> {
    signal.throwIfAborted();
    // Confirm our own Node accepts share.join before redeeming the invite on
    // the remote sharing Node, so a refused write never mutates the sharer.
    const guard = guardFor(ownNode);
    if (guard) await guard.preflight(nameOf(API.shareJoin), this.preflightPayload(), signal);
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
    const shared = this.#shared;
    await commandWithin((sig) => addShared(withSignal(ownNode, sig), shared.share, shared.reach!), {
      signal,
      message:
        "The invite was accepted. Check shared conversations before trying to save it again.",
    });
    signal.throwIfAborted();
    return id;
  }
}
