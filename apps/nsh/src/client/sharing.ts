import { create, fromBinary } from "@bufbuild/protobuf";
import { Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  AUDIT,
  type AuditEvent,
  answerReview,
  decodeAuditEvent,
  decodeReview,
  decodeShare,
  decodeShared,
  encodeShareLink,
  generateInviteKey,
  getRelays,
  type Item,
  REVIEWS,
  type Reach,
  type Review,
  removeShared,
  revokeShare,
  SHARED,
  SHARES,
  type Share,
  type Shared,
  ShareInvitationSchema,
  type ShareLevel,
  ShareLinkSchema,
  shareInvite,
} from "@vandra/app";
import { sharePage } from "../../../web/src/sessions/shareAddress.ts";
import { inviteScope, type ShareScope, shareValidation } from "../views/shareValidation.ts";
import {
  CommandTracker,
  DecisionCommands,
  PreviousWrite,
  SettingsWrites,
  type TrackedCommand,
} from "./device-commands.ts";
import { hex } from "./outbox.ts";
import { nodeAccessLost, SettingsMirrors } from "./settings-mirrors.ts";
import {
  COMMAND_TIMEOUT_MS,
  commandWithin,
  READ_TIMEOUT_MS,
  readWithin,
  withSignal,
} from "./timeout.ts";
import { type RecoveryState, type WriteRecovery, writeRecovery } from "./write-recovery.ts";

export type SharingSnapshot = {
  shares: Share[];
  shared: Shared[];
  reviews: Review[];
  audit: AuditEvent[];
  pending: boolean;
  recoveries?: WriteRecovery[];
  pendingActions?: ReadonlySet<string>;
  syncing?: boolean;
  error: string;
  commands: ReadonlyMap<string, TrackedCommand<"allow" | "deny">>;
};
const MAX_UNCONFIRMED = 16;

type Creation = RecoveryState & {
  node: string;
  session: string;
  request: {
    title: string;
    level: ShareLevel;
    expiresMs: bigint;
    scope: ReturnType<typeof inviteScope>;
    review: boolean;
  };
  controller?: AbortController;
  id?: Uint8Array;
  link?: (invite: Uint8Array) => string;
  resolvedLink?: string;
};

export class SharingClient {
  snapshot: SharingSnapshot = {
    shares: [],
    shared: [],
    reviews: [],
    audit: [],
    pending: false,
    pendingActions: new Set(),
    error: "",
    commands: new Map(),
  };
  #remote?: Remote;
  #node = "";
  #reach?: Reach;
  #origin = "";
  #active = false;
  #generation = 0;
  #attachGen = 0;
  #writes = new SettingsWrites(() => this.#publishBusy());
  stopWaiting(key: string) {
    if (key.startsWith("create:"))
      this.#unconfirmed.get(this.#at(key.slice(7)))?.controller?.abort();
    else if (key.startsWith("join:")) this.#joins.stopWaiting(this.#node, key.slice(5), "join");
    else this.#writes.stop(this.#node, key);
  }
  #streams = new SettingsMirrors(
    (syncing) => this.#update({ syncing }),
    (cause) => this.#failed(cause),
  );
  #failed(cause: unknown) {
    if (nodeAccessLost(cause)) this.attach(undefined);
    this.#update({ error: String(cause) });
  }

  #listeners = new Set<(state: SharingSnapshot) => void>();
  // By Node and conversation, a share sent and not answered. Its invite key is
  // nowhere else: only here can its link still be made.
  #unconfirmed = new Map<string, Creation>();
  #joins = new CommandTracker<"join">(() => this.#publishBusy());
  #commands = new DecisionCommands(() =>
    this.#update({ commands: this.#commands.snapshot(this.#node) }),
  );
  pruneNodes(present: ReadonlySet<string>) {
    this.#commands.pruneNodes(present);
    this.#joins.pruneNodes(present);
    this.#writes.pruneNodes(present);
    for (const [key, entry] of this.#unconfirmed) {
      if (present.has(entry.node)) continue;
      this.#unconfirmed.delete(key);
      entry.controller?.abort();
    }
  }

  watch(listener: (state: SharingSnapshot) => void) {
    this.#listeners.add(listener);
    listener(this.snapshot);
    return () => {
      this.#listeners.delete(listener);
    };
  }
  #update(value: Partial<SharingSnapshot>) {
    const generation = this.#attachGen;
    const current = () => generation === this.#attachGen;
    const recoveries = this.#writes.recoveries(this.#node, this.#remote, current);
    recoveries.push(...this.#commands.recoveries(this.#node, this.#remote, current, "review"));
    recoveries.push(
      ...this.#joins.recoveries(this.#node, this.#remote, current, "join"),
      ...this.#creationChoices(),
    );
    this.snapshot = { ...this.snapshot, ...value, recoveries };
    for (const listener of this.#listeners) listener(this.snapshot);
  }
  attach(remote?: Remote, node = "", reach?: Reach, origin = "") {
    this.#attachGen++;
    this.#close();
    this.#remote = remote;
    const same = !!node && this.#node === node;
    if (!node && !remote) {
      this.#unconfirmed.clear();
      this.#commands.clear();
      this.#joins.pruneNodes(new Set());
      this.#writes.clear();
    }
    const pendingActions = this.#pending(node);
    this.#node = node;
    this.#reach = reach;
    this.#origin = origin;
    this.#update({
      ...(same ? {} : { shares: [], shared: [], reviews: [], audit: [] }),
      syncing: false,
      pending: pendingActions.size > 0,
      pendingActions,
      error: "",
      commands: this.#commands.snapshot(node),
    });
    this.select(this.#active);
  }
  #close() {
    this.#generation++;
    this.#streams.close();
  }
  select(active: boolean) {
    this.#active = active;
    this.#close();
    const remote = this.#remote;
    this.#update({ syncing: false });
    if (!active || !remote) return;
    const generation = this.#generation;
    const watch = <T>(
      name: string,
      decode: (bytes: Uint8Array) => T,
      publish: (rows: T[]) => void,
    ) => {
      if (generation !== this.#generation) return;
      this.#streams.watch(remote, name, (mirror) => {
        if (generation === this.#generation)
          publish(Array.from(mirror?.rows() ?? [], (row) => decode(row.data)));
      });
    };
    watch(SHARES, decodeShare, (shares) => this.#update({ shares }));
    watch(SHARED, decodeShared, (shared) => {
      // The saved invitation is definitive even if the receipt aged out.
      for (const row of shared) this.#joins.abandon(this.#node, hex(row.id), "join");
      this.#update({ shared });
    });
    watch(REVIEWS, decodeReview, (reviews) => this.#update({ reviews }));
    watch(AUDIT, decodeAuditEvent, (audit) => this.#update({ audit }));
  }
  #require() {
    if (!this.#remote) throw new Error("Connect to the Node first.");
    return this.#remote;
  }
  #pending(node: string) {
    const active = this.#writes.pending(node);
    for (const [id, command] of this.#joins.snapshot(node))
      if (command.phase === "pending") active.add(`join:${id}`);
    for (const entry of this.#unconfirmed.values())
      if (entry.node === node && entry.controller) active.add(`create:${entry.session}`);
    return active;
  }
  #publishBusy() {
    const active = this.#pending(this.#node);
    this.#update({ pending: active.size > 0, pendingActions: active });
  }
  create(
    session: string,
    title: string,
    items: Item[],
    choice: { level: ShareLevel; expiresMs: bigint; scope: ShareScope; review: boolean },
  ): Promise<string> {
    const invalid = shareValidation(choice.level, choice.expiresMs, choice.scope, Date.now());
    if (invalid) return Promise.reject(new Error(invalid));
    // Keep only the selected IDs, never the conversation's messages or attachments.
    return this.#create(session, { title, ...choice, scope: inviteScope(choice.scope, items) });
  }
  #create(session: string, request: Creation["request"]): Promise<string> {
    const reach = this.#reach;
    const origin = this.#origin;
    if (!reach) return Promise.reject(new Error("Connect to the Node first."));
    if (this.unconfirmed(session))
      return Promise.reject(new Error("Check the share made before first."));
    if (this.#unconfirmed.size >= MAX_UNCONFIRMED)
      return Promise.reject(new Error("Check your outstanding shares before creating another."));
    const at = this.#at(session);
    const entry: Creation = {
      node: this.#node,
      session,
      request,
      controller: new AbortController(),
    };
    const connection = this.#attachGen;
    const remote = this.#require();
    const signal = entry.controller!.signal;
    this.#unconfirmed.set(at, entry);
    this.#update({ error: "" });
    this.#publishBusy();
    const make = async () => {
      const relays = await readWithin((sig) => getRelays(withSignal(remote, sig)), {
        ms: READ_TIMEOUT_MS,
        signal,
      });
      if (connection !== this.#attachGen) throw new Error("The Node changed.");
      const page = sharePage(origin, relays.states);
      if (page === "/") throw new Error("The Node has no web address for share links.");
      const key = generateInviteKey();
      const link = (invite: Uint8Array) =>
        `${page}#/share/${encodeShareLink(create(ShareLinkSchema, { invite, inviteSeed: key.seed, reach: { ...reach, relays: relays.urls } }))}`;
      entry.link = link;
      const invite = await commandWithin(
        (sig) =>
          shareInvite(withSignal(remote, sig), {
            session,
            ...request,
            inviteKey: key.publicKey,
          }),
        {
          ms: COMMAND_TIMEOUT_MS,
          remote,
          signal,
          onLate: (lateInvite) => {
            if (this.#unconfirmed.get(at) !== entry) return;
            entry.resolvedLink = link(lateInvite);
            if (this.#node === entry.node) this.#update({});
          },
          onLateError: (cause) => {
            if (this.#unconfirmed.get(at) !== entry) return;
            if (cause instanceof Uncertain && cause.id.length && !entry.id?.length) {
              entry.id = cause.id.slice();
              if (this.#node === entry.node) this.#update({});
            }
            if (cause instanceof Failure) {
              this.#unconfirmed.delete(at);
              if (this.#node === entry.node) this.#update({ error: cause.message });
            }
          },
        },
      );
      const resolved = link(invite);
      if (connection !== this.#attachGen) {
        entry.resolvedLink = resolved;
        throw new Error("The Node changed. Check the original share.");
      }
      return resolved;
    };
    return make()
      .catch((cause) => {
        if (this.#unconfirmed.get(at) === entry) {
          if (cause instanceof Uncertain && !entry.id) entry.id = cause.id.slice();
          if (this.#node === entry.node && !entry.resolvedLink && !(cause instanceof Uncertain))
            this.#failed(cause);
        }
        throw cause;
      })
      .finally(() => {
        if (this.#unconfirmed.get(at) !== entry) return;
        entry.controller = undefined;
        if (!entry.id && !entry.resolvedLink) this.#unconfirmed.delete(at);
        if (this.#node === entry.node) this.#publishBusy();
      });
  }
  #at(session: string) {
    return `${this.#node}:${session}`;
  }
  /** A creation is still running or its original link has yet to be recovered. */
  unconfirmed(session: string): boolean {
    return this.#unconfirmed.has(this.#at(session));
  }
  #creationChoices(): WriteRecovery[] {
    const connection = this.#attachGen;
    const choices: WriteRecovery[] = [];
    for (const [at, entry] of this.#unconfirmed) {
      if (entry.node !== this.#node || entry.controller || entry.resolvedLink) continue;
      choices.push(
        writeRecovery(
          entry,
          `create:${entry.session}`,
          () =>
            connection === this.#attachGen &&
            this.#remote?.state === "connected" &&
            !!this.#reach &&
            this.#unconfirmed.get(at) === entry &&
            !entry.resolvedLink,
          () => this.checkCreated(entry.session),
          (retrying) => {
            this.#unconfirmed.delete(at);
            if (!retrying) this.#update({ error: "" });
          },
          () => this.#create(entry.session, entry.request),
        ),
      );
    }
    return choices;
  }
  abandonCreated(session: string) {
    return (
      this.#creationChoices()
        .find((item) => item.action === `create:${session}`)
        ?.abandon() ?? false
    );
  }
  async checkCreated(session: string): Promise<string | undefined> {
    const at = this.#at(session);
    const held = this.#unconfirmed.get(at);
    if (!held) return undefined;
    if (held.controller || held.lookup === "checking")
      throw new Error("The Node is still making the share. Check again in a moment.");
    if (!held.resolvedLink) {
      const id = held.id;
      if (!id?.length) throw new Error("This share has no recorded command ID to verify.");
      const remote = this.#require();
      const connection = this.#attachGen;
      held.lookup = "checking";
      this.#update({});
      try {
        const outcome = await readWithin(() => remote.outcome(id), { ms: READ_TIMEOUT_MS });
        if (this.#unconfirmed.get(at) !== held || connection !== this.#attachGen)
          throw new Error("The Node changed.");
        if (!held.resolvedLink) {
          if (outcome.state === "pending") {
            held.lookup = "pending";
            throw new Error("The Node is still making the share. Check again in a moment.");
          }
          if (outcome.state === "rejected") {
            this.#unconfirmed.delete(at);
            throw new Error(outcome.message);
          }
          if (outcome.state !== "accepted") {
            held.lookup = "missing";
            throw new Error("The Node has no record of this share. Its outcome is unknown.");
          }
          held.resolvedLink = held.link!(
            fromBinary(ShareInvitationSchema, outcome.result ?? new Uint8Array()).token,
          );
        }
      } catch (cause) {
        if (held.lookup === "checking") held.lookup = "failed";
        if (this.#node === held.node) this.#update({});
        throw cause;
      }
    }
    this.#unconfirmed.delete(at);
    this.#update({ error: "" });
    return held.resolvedLink;
  }
  async #change(key: string, send: (remote: Remote) => Promise<void>) {
    const remote = this.#require();
    const generation = this.#generation;
    this.#update({ error: "" });
    try {
      await this.#writes.submit(this.#node, key, remote, (sig) => send(withSignal(remote, sig)), {
        retry: () => this.#change(key, send),
      });
    } catch (cause) {
      if (
        generation === this.#generation &&
        !(cause instanceof Uncertain) &&
        !(cause instanceof PreviousWrite)
      )
        this.#failed(cause);
      throw cause;
    }
  }
  revoke(id: Uint8Array) {
    return this.#change(`revoke:${hex(id)}`, (remote) => revokeShare(remote, id));
  }
  remove(id: Uint8Array) {
    return this.#change(`remove:${hex(id)}`, (remote) => removeShared(remote, id));
  }
  async redeem(id: string, accept: (signal: AbortSignal) => Promise<string>, signal?: AbortSignal) {
    signal?.throwIfAborted();
    const node = this.#node;
    const remote = this.#require();
    const connection = this.#attachGen;
    const unknown = (command: Uint8Array = new Uint8Array()) =>
      new Uncertain(
        command,
        "The invitation outcome is unknown. Check Shared with me before trying again.",
      );
    const previous = this.#joins.get(node, id, "join");
    if (previous?.phase === "accepted" || this.snapshot.shared.some((row) => hex(row.id) === id))
      return id;
    if (previous?.phase === "uncertain") {
      await this.#joins.check(node, id, remote);
      if (this.#attachGen !== connection) throw new Error("The Node changed.");
      const checked = this.#joins.get(node, id, "join");
      if (checked?.phase === "accepted" || this.snapshot.shared.some((row) => hex(row.id) === id))
        return id;
      if (checked?.phase === "rejected") throw new Error(checked.error);
      throw unknown();
    }
    try {
      await this.#joins.run(
        node,
        id,
        "join",
        async (stop) => {
          await accept(stop);
          return { accepted: true };
        },
        { timeoutMs: 30000, signal, uncertainOnCancel: true, retry: () => this.redeem(id, accept) },
      );
    } catch (cause) {
      if (cause instanceof Uncertain) {
        if (
          connection === this.#attachGen &&
          this.snapshot.shared.some((row) => hex(row.id) === id)
        ) {
          this.#joins.abandon(node, id, "join");
          return id;
        }
        throw unknown(cause.id);
      }
      throw cause;
    }
    if (this.#attachGen !== connection) throw new Error("The Node changed.");
    return id;
  }
  answer(id: string, allow: boolean): Promise<void> {
    const remote = this.#require();
    return this.#commands.decide(
      this.#node,
      id,
      allow,
      (sig) => answerReview(withSignal(remote, sig), id, allow),
      remote,
      () => this.answer(id, allow),
    );
  }
  check(id: string) {
    return this.#commands.check(this.#node, id, this.#require());
  }
  abandon(id: string) {
    return this.#commands.abandon(this.#node, id);
  }
}
