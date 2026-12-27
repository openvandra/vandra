import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { openKeypair, validName } from "@openvandra/keywire";
import type { StoredDevice } from "@openvandra/keywire/nodekit";
import { type Shared, SharedSchema } from "@vandra/app";
import { shareId, verifiedInvite } from "../../../web/src/sessions/guestModel.ts";
import { shareValue } from "../../../web/src/sessions/shareAddress.ts";
import { dialShare } from "./guest-connection.ts";
import type { IdentityStore } from "./identity-store.ts";
import { generateIdentity } from "./pair.ts";

const hex = (bytes: Uint8Array) =>
  Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
function bytes(value: unknown, length?: number) {
  if (
    typeof value !== "string" ||
    value.length % 2 ||
    !/^[0-9a-f]*$/.test(value) ||
    (length !== undefined && value.length !== length * 2)
  )
    throw new Error("Invalid saved anonymous identity.");
  return Uint8Array.from(value.match(/../g) ?? [], (b) => Number.parseInt(b, 16));
}
type RecordValue = { name: string; shared: string; privateKey: string; publicKey: string };
export class AnonymousShares {
  #rows: RecordValue[] = [];
  #loaded = false;
  #busy = false;
  constructor(private store: IdentityStore) {}
  async load() {
    if (this.#loaded) return;
    const text = await this.store.load();
    if (text !== null) {
      if (new TextEncoder().encode(text).length > 65536)
        throw new Error("Saved anonymous shares exceed the limit.");
      const data = JSON.parse(text);
      if (!Array.isArray(data) || data.length > 64)
        throw new Error("Invalid saved anonymous shares.");
      for (const row of data) {
        if (!row || typeof row.name !== "string" || !validName(row.name))
          throw new Error("Invalid saved anonymous name.");
        bytes(row.privateKey, 32);
        bytes(row.publicKey, 32);
        const shared = fromBinary(SharedSchema, bytes(row.shared));
        if (shared.id.length !== 16 || !shared.grant || !shared.reach)
          throw new Error("Invalid saved anonymous share.");
      }
      this.#rows = data;
    }
    this.#loaded = true;
  }
  list() {
    return this.#rows.map((row) => ({
      id: shareId(fromBinary(SharedSchema, bytes(row.shared)).id),
      name: row.name,
      title: fromBinary(SharedSchema, bytes(row.shared)).grant!.title,
    }));
  }
  async get(id: string) {
    await this.load();
    const row = this.#rows.find(
      (row) => shareId(fromBinary(SharedSchema, bytes(row.shared)).id) === id,
    );
    if (!row) return undefined;
    return {
      shared: fromBinary(SharedSchema, bytes(row.shared)),
      identity: {
        keypair: await openKeypair({
          kind: "raw-v1",
          privateKey: bytes(row.privateKey, 32),
          publicKey: bytes(row.publicKey, 32),
        }),
      },
    };
  }
  async save(name: string, shared: Shared, sealed: StoredDevice["sealed"]) {
    if (sealed.kind !== "raw-v1" || !validName(name))
      throw new Error("Invalid anonymous identity.");
    await this.load();
    const id = shareId(shared.id),
      rows = this.#rows.filter(
        (row) => shareId(fromBinary(SharedSchema, bytes(row.shared)).id) !== id,
      );
    rows.push({
      name,
      shared: hex(toBinary(SharedSchema, shared)),
      privateKey: hex(sealed.privateKey),
      publicKey: hex(sealed.publicKey),
    });
    await this.#write(rows);
  }
  async remove(id: string) {
    await this.load();
    await this.#write(
      this.#rows.filter((row) => shareId(fromBinary(SharedSchema, bytes(row.shared)).id) !== id),
    );
  }
  async #write(rows: RecordValue[]) {
    if (this.#busy) throw new Error("Wait for the current anonymous-share change.");
    const text = JSON.stringify(rows);
    if (rows.length > 64 || new TextEncoder().encode(text).length > 65536)
      throw new Error("Remove a saved anonymous share before adding another.");
    this.#busy = true;
    try {
      if (rows.length) await this.store.save(text);
      else await this.store.delete();
      this.#rows = rows;
    } finally {
      this.#busy = false;
    }
  }
}

export class OpenAnonymousInvite {
  readonly view: ReturnType<typeof verifiedInvite>;
  #sealed?: StoredDevice["sealed"];
  #shared?: Shared;
  #name = "";
  constructor(private value: string) {
    if (value.length > 16384) throw new Error("Share links are limited to 16 KiB.");
    const parsed = shareValue(value);
    if (!parsed) throw new Error("Invalid share link.");
    this.value = parsed;
    this.view = verifiedInvite(parsed);
  }
  async open(name: string, store: AnonymousShares, signal: AbortSignal) {
    signal.throwIfAborted();
    if (!validName(name)) throw new Error("Enter a visible name of at most 64 UTF-8 bytes.");
    const saved = await store.get(this.view.id);
    if (saved) return this.view.id;
    if (store.list().length >= 64) throw new Error("Remove a saved anonymous share first.");
    this.#sealed ??= await generateIdentity();
    if (!this.#shared) {
      verifiedInvite(this.value);
      const { link, token, grant } = this.view;
      const identity = { keypair: await openKeypair(this.#sealed) };
      const conn = await dialShare(
        identity,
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
    await store.save(this.#name, this.#shared, this.#sealed);
    signal.throwIfAborted();
    return this.view.id;
  }
}
