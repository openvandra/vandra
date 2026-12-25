import { create } from "@bufbuild/protobuf";
import { generateSealedKeypair, KeywireError, validName } from "@openvandra/keywire";
import { type Shared, SharedSchema } from "@vandra/app";
import {
  AnonymousShareLimitError,
  anonymousShareLimit,
  anonymousShares,
  loadAnonymousShare,
  saveAnonymousShare,
} from "./anonymousShares.ts";
import { dialShare } from "./guestConnection.ts";
import { verifiedInvite } from "./guestModel.ts";

export class OpenAnonymousInvite {
  readonly view: ReturnType<typeof verifiedInvite>;
  #keys?: Awaited<ReturnType<typeof generateSealedKeypair>>;
  #shared?: Shared;
  #name?: string;
  constructor(private readonly value: string) {
    this.view = verifiedInvite(value);
  }
  get accepted() {
    return this.#shared !== undefined;
  }
  async open(name: string, signal: AbortSignal): Promise<string> {
    signal.throwIfAborted();
    if (!validName(name)) throw new Error("Name must be visible text of at most 64 UTF-8 bytes");
    if (!this.#keys) {
      const saved = await loadAnonymousShare(this.view.id);
      signal.throwIfAborted();
      if (saved) return this.view.id;
      if ((await anonymousShares()).length >= anonymousShareLimit)
        throw new AnonymousShareLimitError();
      this.#keys = await generateSealedKeypair();
    }
    if (!this.#shared) {
      try {
        verifiedInvite(this.value);
      } catch {
        throw new KeywireError("refused");
      }
      const { link, token, grant } = this.view;
      const conn = await dialShare(
        { keypair: this.#keys.keypair },
        undefined,
        link.reach!,
        link.invite,
        signal,
        link.inviteSeed,
      );
      try {
        const share = await conn.acceptInvite(link.invite, link.inviteSeed, {
          data: new TextEncoder().encode(name),
          signal,
        });
        this.#shared = create(SharedSchema, { id: token.shareId, share, reach: link.reach, grant });
        this.#name = name;
      } finally {
        conn.close();
      }
    }
    signal.throwIfAborted();
    await saveAnonymousShare(this.#shared, this.#name!, this.#keys);
    signal.throwIfAborted();
    return this.view.id;
  }
}
