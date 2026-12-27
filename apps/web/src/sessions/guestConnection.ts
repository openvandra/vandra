import { fromBinary } from "@bufbuild/protobuf";
import {
  dialGuest,
  dialGuestRelay,
  type GuestConn,
  isKeywireError,
  KeywireError,
  type Roster,
  TokenKind,
  verifyToken,
} from "@openvandra/keywire";
import {
  Failure,
  type Mirror,
  type Remote,
  type RemoteState,
  State,
} from "@openvandra/keywire/state";
import {
  DOMAIN,
  type Reach,
  type Shared,
  type SharedSession,
  SharedSessionSchema,
} from "@vandra/app";
import { APP } from "../node/network.ts";
import { type GuestIdentity, guestIdentityOptions } from "./guestIdentity.ts";
import { guestPaths, sameKey, shareId } from "./guestModel.ts";
import { forgetSharedEdits } from "./translationEdits.ts";

export async function dialShare(
  identity: GuestIdentity,
  roster: Roster | undefined,
  reach: Reach,
  token: Uint8Array,
  signal: AbortSignal,
  inviteSeed?: Uint8Array,
): Promise<GuestConn> {
  let verified: ReturnType<typeof verifyToken>;
  try {
    verified = verifyToken(token, reach.network, Date.now(), DOMAIN);
  } catch {
    throw new KeywireError("refused");
  }
  if (
    !sameKey(verified.nodeKey, reach.nodeKey) ||
    (inviteSeed
      ? verified.kind !== TokenKind.INVITE
      : verified.kind !== TokenKind.SHARE ||
        verified.anonymous !== !identity.network ||
        !sameKey(verified.grantee, identity.network ?? identity.keypair.publicKey))
  )
    throw new KeywireError("refused");
  const opts = {
    domain: DOMAIN,
    app: APP,
    network: reach.network.slice(),
    remote: reach.nodeKey.slice(),
    keypair: identity.keypair,
    ...(identity.network
      ? { guestNetwork: identity.network, roster: roster! }
      : { anonymous: true as const }),
    signal,
  };
  for (const path of guestPaths(reach)) {
    signal.throwIfAborted();
    try {
      return path.kind === "direct"
        ? await dialGuest(path.url, { ...opts, ...(!inviteSeed ? { share: token } : {}) })
        : await dialGuestRelay(path.url, { ...opts, token, ...(inviteSeed ? { inviteSeed } : {}) });
    } catch (error) {
      signal.throwIfAborted();
      if (
        isKeywireError(error, "refused") ||
        isKeywireError(error, "busy") ||
        isKeywireError(error, "share-ended")
      )
        throw error;
    }
  }
  throw new Error("Sharing Node is unreachable");
}

export interface GuestSnapshot {
  state: RemoteState | "ended";
  // Failed attempts since it was last connected.
  retries: number;
  view?: SharedSession;
}

export class GuestConnection {
  client?: Remote;
  #state?: State;
  #unwatch?: () => void;
  #mirror?: Mirror;
  #snapshot: GuestSnapshot = { state: "waiting", retries: 0 };
  #listeners = new Set<() => void>();
  #abort = new AbortController();
  #check: ReturnType<typeof setInterval>;
  #expiry?: ReturnType<typeof setTimeout>;
  #reach: Reach;
  #closed = false;

  constructor(
    readonly shared: Shared,
    identity: GuestIdentity,
  ) {
    this.#reach = shared.reach!;
    void this.#open(identity).catch(() => {
      if (!this.#closed) this.#set({ ...this.#snapshot, state: "waiting" });
    });
    this.#check = setInterval(() => {
      const error = this.#mirror?.error;
      const code = error instanceof Failure ? error.code : undefined;
      if (code === "forbidden" || code === "not_found") this.#end();
    }, 1000);
    this.#scheduleExpiry(shared.grant?.expiresMs ?? 0n);
  }
  async #open(identity: GuestIdentity) {
    const shared = this.shared;
    const state = await State.open({ collections: [] });
    if (this.#closed) {
      await state.close();
      return;
    }
    this.#state = state;
    this.client = state.guest(
      async () => {
        await Promise.resolve();
        if (this.#closed) throw new Error("Guest connection closed");
        const expiry = shared.grant?.expiresMs ?? 0n;
        if (expiry && expiry <= BigInt(Date.now())) {
          this.#end();
          throw new KeywireError("refused");
        }
        const opts = await guestIdentityOptions(identity);
        return dialShare(identity, opts.roster, this.#reach, shared.share, this.#abort.signal);
      },
      {
        onError: (error) => {
          if (isKeywireError(error, "share-ended") || isKeywireError(error, "refused")) this.#end();
          else if (!this.#closed)
            this.#set({ ...this.#snapshot, retries: this.#snapshot.retries + 1 });
        },
      },
    );
    this.#unwatch = this.client.watch((state) => {
      if (this.#closed) return;
      this.#set(
        state === "connected"
          ? { ...this.#snapshot, state, retries: 0 }
          : { ...this.#snapshot, state },
      );
    });
    this.#mirror = this.client.mirror(`share/${shareId(shared.id)}`, () => {
      const row = this.#mirror?.get("session");
      if (!row) return;
      const view = fromBinary(SharedSessionSchema, row.data);
      // Reach can change; its Node identity cannot.
      if (
        view.reach &&
        sameKey(view.reach.network, shared.reach!.network) &&
        sameKey(view.reach.nodeKey, shared.reach!.nodeKey)
      )
        this.#reach = view.reach;
      this.#set({ ...this.#snapshot, view });
      this.#scheduleExpiry(view.expiresMs);
    });
    this.#set({ ...this.#snapshot });
  }
  snapshot = () => this.#snapshot;
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  };
  close() {
    if (this.#closed) return;
    this.#closed = true;
    clearInterval(this.#check);
    clearTimeout(this.#expiry);
    this.#abort.abort();
    this.#mirror?.close();
    this.#unwatch?.();
    this.client?.close();
    void this.#state?.close();
  }
  #end() {
    forgetSharedEdits(this.shared);
    this.#set({ ...this.#snapshot, state: "ended" });
    this.close();
  }
  #scheduleExpiry(ms: bigint) {
    clearTimeout(this.#expiry);
    if (!ms) return;
    const delay = Number(ms - BigInt(Date.now()));
    if (delay <= 0) {
      this.#end();
      return;
    }
    this.#expiry = setTimeout(() => this.#scheduleExpiry(ms), Math.min(delay, 2_147_483_647));
  }
  #set(next: GuestSnapshot) {
    this.#snapshot = next;
    for (const listener of this.#listeners) listener();
  }
}

// Only mounted shared conversations retain a connection, with a fixed upper bound.
export class GuestConnections {
  #open = new Map<string, { connection: GuestConnection; refs: number }>();
  #listeners = new Set<() => void>();
  constructor(readonly identity: GuestIdentity) {}
  acquire(shared: Shared) {
    const id = shareId(shared.id);
    let held = this.#open.get(id);
    if (!held) {
      if (this.#open.size >= 32) throw new Error("Too many open shares");
      const connection = new GuestConnection(shared, this.identity);
      held = { connection, refs: 0 };
      this.#open.set(id, held);
      connection.subscribe(this.#emit);
      this.#emit();
    }
    held.refs++;
    return held.connection;
  }
  release(id: string) {
    const held = this.#open.get(id);
    if (!held || --held.refs > 0) return;
    held.connection.close();
    this.#open.delete(id);
    this.#emit();
  }
  state(id: string) {
    return this.#open.get(id)?.connection.snapshot().state;
  }
  subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  };
  close() {
    for (const { connection } of this.#open.values()) connection.close();
    this.#open.clear();
    this.#emit();
  }
  #emit = () => {
    for (const listener of this.#listeners) listener();
  };
}
