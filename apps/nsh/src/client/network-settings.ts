import { fromBinary } from "@bufbuild/protobuf";
import { MAX_RELAYS } from "@openvandra/keywire";
import { Failure, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  ADMISSION,
  type AdmissionSettings,
  AppCommands,
  checkUpdate,
  configureAdmission,
  decodeAdmission,
  decodeHttps,
  decodeLan,
  decodePairing,
  decodePassword,
  decodeUpdate,
  getRelays,
  HTTPS,
  type Https,
  type Invite,
  InviteSchema,
  installUpdate,
  LAN,
  type Lan,
  openInvite,
  PAIRINGS,
  PASSWORD,
  type Pairing,
  type Password,
  type Relays,
  renameNetwork,
  setHttps,
  setLan,
  setPassword,
  setRelays,
  setUpdateAutoCheck,
  UPDATE,
  type Update,
} from "@vandra/app";
import {
  DecisionCommands,
  PreviousWrite,
  SettingsWrites,
  type TrackedCommand,
} from "./device-commands.ts";
import { nodeAccessLost, SettingsMirrors } from "./settings-mirrors.ts";
import { readWithin, withSignal } from "./timeout.ts";
import type { WriteRecovery } from "./write-recovery.ts";

export type NetworkPage =
  | "joining"
  | "name"
  | "lan"
  | "https"
  | "password"
  | "relays"
  | "pair"
  | "updates"
  | "add";
export type NetworkSettingsSnapshot = {
  methods?: readonly AdmissionSettings[];
  lan?: Lan;
  https?: Https;
  password?: Password;
  relays?: Relays;
  invite?: Invite;
  update?: Update;
  running?: boolean;
  pairings: Pairing[];
  pending: boolean;
  recoveries?: WriteRecovery[];
  syncing?: boolean;
  pendingActions: ReadonlySet<string>;
  error: string;
  commands: ReadonlyMap<string, TrackedCommand<"allow" | "deny">>;
};

// The sidebar can start a rename without mounting the settings page.
// Let it follow this client's current Node across reconnects.
export type RenameRequest = Promise<void> & {
  watchRecovery?: NetworkSettingsClient["watch"];
};

// Management mounts at most two extra collections; conversation mirrors have their own budget.
export class NetworkSettingsClient {
  snapshot: NetworkSettingsSnapshot = {
    pairings: [],
    pending: false,
    pendingActions: new Set(),
    error: "",
    commands: new Map(),
  };
  #remote?: Remote;
  #node = "";
  #page?: NetworkPage;
  #streams = new SettingsMirrors(
    (syncing) => this.#update({ syncing }),
    (cause) => this.#failed(cause),
  );
  #failed(cause: unknown) {
    if (nodeAccessLost(cause)) this.attach(undefined);
    this.#update({ error: String(cause) });
  }
  // Once requested, navigation may only look up a code. Giving up is not
  // permission to generate a replacement on the next reconnect.
  #requestedCodes = new Set<string>();
  #refresh?: AbortController;
  #generation = 0;
  #latest = new Map<string, AbortSignal>();
  #writes = new SettingsWrites(() => this.#publishBusy());
  stopWaiting(key: string) {
    this.#writes.stop(this.#node, key);
  }
  #listeners = new Set<(value: NetworkSettingsSnapshot) => void>();
  #commands = new DecisionCommands(() =>
    this.#update({ commands: this.#commands.snapshot(this.#node) }),
  );
  pruneNodes(present: ReadonlySet<string>) {
    this.#commands.pruneNodes(present);
    this.#writes.pruneNodes(present);
    for (const node of this.#requestedCodes)
      if (!present.has(node)) this.#requestedCodes.delete(node);
  }

  watch(listener: (value: NetworkSettingsSnapshot) => void) {
    this.#listeners.add(listener);
    listener(this.snapshot);
    return () => {
      this.#listeners.delete(listener);
    };
  }
  attach(remote: Remote | undefined, node = "") {
    this.#streams.close();
    this.#refresh?.abort();
    this.#refresh = undefined;
    if (!node && !remote) {
      this.#writes.clear();
      this.#commands.clear();
      this.#requestedCodes.clear();
    }
    const pendingActions = this.#writes.pending(node);
    this.#remote = remote;
    const same = !!node && this.#node === node;
    this.#node = node;
    this.#generation++;
    this.#update({
      ...(same
        ? {}
        : {
            methods: undefined,
            lan: undefined,
            https: undefined,
            password: undefined,
            relays: undefined,
            invite: undefined,
            update: undefined,
            pairings: [],
          }),
      running: false,
      syncing: false,
      pending: pendingActions.size > 0,
      pendingActions,
      error: "",
      commands: this.#commands.snapshot(node),
    });
    this.select(this.#page);
  }
  select(page?: NetworkPage) {
    this.#streams.close();
    this.#refresh?.abort();
    this.#refresh = undefined;
    this.#latest.clear();
    this.#page = page;
    const generation = ++this.#generation;
    const remote = this.#remote;
    this.#update({
      syncing: false,
      error: "",
      ...(page === "joining" ? { methods: undefined, password: undefined } : {}),
    });
    if (!remote || !page) return;
    if (page === "joining") {
      this.#streams.watch(remote, ADMISSION, (mirror) => {
        if (generation !== this.#generation) return;
        this.#update({
          methods: mirror && Array.from(mirror.rows(), (row) => decodeAdmission(row.data)),
        });
      });
    }
    const collections = {
      lan: LAN,
      https: HTTPS,
      password: PASSWORD,
      joining: PASSWORD,
      pair: PAIRINGS,
      updates: UPDATE,
    };
    if (generation !== this.#generation) return;
    if (page in collections) {
      this.#streams.watch(remote, collections[page as keyof typeof collections], (mirror) => {
        if (generation !== this.#generation) return;
        this.#latest.delete(page === "updates" ? "update" : page === "joining" ? "password" : page);
        const rows = Array.from(mirror?.rows() ?? []);
        const row = rows[0];
        if (page === "lan") this.#update({ lan: row ? decodeLan(row.data) : undefined });
        if (page === "https") this.#update({ https: row ? decodeHttps(row.data) : undefined });
        if (page === "password" || page === "joining")
          this.#update({ password: row ? decodePassword(row.data) : undefined });
        if (page === "updates") this.#update({ update: row ? decodeUpdate(row.data) : undefined });
        if (page === "pair") this.#update({ pairings: rows.map((row) => decodePairing(row.data)) });
      });
    }
    if (generation !== this.#generation) return;
    if ((page === "pair" || page === "add") && !this.snapshot.invite) {
      // Opening a code replaces the last one. Navigation must never retry a
      // write, even when the user left before seeing the result.
      const held = this.#writes.snapshot(this.#node).get("invite");
      if ((!held && !this.#requestedCodes.has(this.#node)) || held?.phase === "uncertain")
        void this.refresh().catch(() => {});
      else if (held?.phase !== "pending")
        this.#update({
          error: held?.error || "Request a new code when you are ready.",
        });
    } else if (page === "relays") void this.refresh().catch(() => {});
    else if (page === "add") void this.#loadRelays();
  }
  #require() {
    if (!this.#remote) throw new Error("Connect to the Node first.");
    return this.#remote;
  }
  #update(value: Partial<NetworkSettingsSnapshot>) {
    const generation = this.#generation;
    const current = () => generation === this.#generation;
    const recoveries = this.#writes.recoveries(this.#node, this.#remote, current);
    recoveries.push(...this.#commands.recoveries(this.#node, this.#remote, current, "pairing"));
    this.snapshot = { ...this.snapshot, ...value, recoveries };
    for (const listener of this.#listeners) listener(this.snapshot);
  }
  #publishBusy() {
    const active = this.#writes.pending(this.#node);
    this.#update({ pending: active.size > 0, pendingActions: active });
  }
  async #run<T>(
    actionKey: string,
    action: (remote: Remote, signal: AbortSignal) => Promise<T>,
    commit?: (value: T) => Partial<NetworkSettingsSnapshot>,
    opts: {
      retry?: () => Promise<unknown>;
      kind?: "slow";
      confirmBusy?: boolean;
      recover?: (result: Uint8Array) => T;
    } = {},
  ): Promise<void> {
    const remote = this.#require();
    const generation = this.#generation;
    const key = actionKey.startsWith("password:")
      ? "password"
      : actionKey.startsWith("refresh:")
        ? "invite"
        : actionKey;
    // Checking for updates and installing one can publish the same record.
    const record = key.startsWith("update:") ? "update" : key;
    const node = this.#node;
    const invite = this.snapshot.invite;
    let current: AbortSignal;
    this.#update({ error: "" });
    try {
      await this.#writes.submit(
        this.#node,
        actionKey,
        remote,
        (signal) => {
          current = signal;
          this.#latest.set(record, signal);
          return action(withSignal(remote, signal), signal);
        },
        {
          key,
          timeoutMs: opts.kind === "slow" ? 120_000 : undefined,
          recover: opts.recover,
          retry: opts.retry ?? (() => this.#run(actionKey, action, commit, opts)),
          commit: (value) => {
            if (
              commit &&
              (key === "invite" ? this.#node === node : this.#latest.get(record) === current)
            )
              this.#update(commit(value));
          },
        },
      );
    } catch (cause) {
      if (
        opts.confirmBusy &&
        generation === this.#generation &&
        cause instanceof Failure &&
        (cause.code === "running" || cause.code === "installing")
      ) {
        this.#update({ running: true });
        throw cause;
      }
      if (
        key === "invite" &&
        cause instanceof PreviousWrite &&
        this.#node === node &&
        this.snapshot.invite &&
        this.snapshot.invite !== invite
      )
        return;
      if (
        generation === this.#generation &&
        !(cause instanceof Uncertain) &&
        !(
          cause instanceof PreviousWrite &&
          this.#writes.snapshot(node).get(key)?.phase === "uncertain"
        )
      )
        this.#failed(cause);
      throw cause;
    }
  }
  async refresh() {
    if (this.#page === "relays") {
      this.#refresh?.abort();
      const request = new AbortController();
      this.#refresh = request;
      const remote = this.#require();
      this.#update({ syncing: true, error: "" });
      try {
        const relays = await readWithin((sig) => getRelays(withSignal(remote, sig)), {
          signal: request.signal,
        });
        if (!request.signal.aborted) this.#update({ relays });
      } catch (cause) {
        if (!request.signal.aborted) this.#failed(cause);
        throw cause;
      } finally {
        if (this.#refresh === request) {
          this.#refresh = undefined;
          this.#update({ syncing: false });
        }
      }
      return;
    }
    if (this.#page === "pair" || this.#page === "add") {
      this.#requestedCodes.add(this.#node);
      const add = this.#page === "add";
      const generation = this.#generation;
      await this.#run(add ? "refresh:add" : "refresh:pair", openInvite, (invite) => ({ invite }), {
        recover: (result) => fromBinary(InviteSchema, result),
        retry: () => this.refresh(),
      });
      if (add && generation === this.#generation) await this.#loadRelays();
      return;
    }
    this.select(this.#page);
  }
  async #loadRelays() {
    const remote = this.#remote;
    if (!remote) return;
    const generation = this.#generation;
    try {
      const relays = await readWithin((sig) => getRelays(withSignal(remote, sig)));
      if (generation === this.#generation) this.#update({ relays });
    } catch (cause) {
      if (generation === this.#generation) this.#failed(cause);
    }
  }
  rename(name: string): RenameRequest {
    return Object.assign(
      this.#run("rename", (remote) => renameNetwork(remote, name)),
      {
        watchRecovery: this.watch.bind(this),
      },
    );
  }
  lan(enabled: boolean) {
    return this.#run(
      "lan",
      (remote) => setLan(remote, enabled),
      (lan) => ({ lan }),
    );
  }
  https(value: Parameters<typeof setHttps>[1]) {
    return this.#run(
      "https",
      (remote) => setHttps(remote, value),
      (https) => ({ https }),
    );
  }
  password(value: string) {
    return this.#run(
      value ? "password:save" : "password:clear",
      (remote) => setPassword(remote, value),
      (password) => ({ password }),
    );
  }
  async configureJoining(
    id: string,
    enabled: boolean,
    values: Uint8Array,
    secrets: Record<string, string>,
  ): Promise<AdmissionSettings> {
    let result: AdmissionSettings | undefined;
    await this.#joiningMutation(`joining:${id}`, async (remote) => {
      result = await configureAdmission(remote, id, enabled, values, secrets);
    });
    return result!;
  }
  joiningPassword(value: string) {
    return this.#joiningMutation(value ? "password:save" : "password:clear", async (remote) => {
      await setPassword(remote, value);
    });
  }
  async #joiningMutation(key: string, action: (remote: Remote) => Promise<void>) {
    const generation = this.#generation;
    // The joining page observes both records independently. Without those
    // mirrors keep the existing single-writer rule for admission settings.
    if (
      this.#page !== "joining" &&
      [...this.snapshot.pendingActions].some(
        (pending) => pending.startsWith("joining:") || pending.startsWith("password:"),
      )
    )
      throw new Error("Wait for the current Node request.");
    await this.#run(
      key,
      async (remote) => {
        try {
          await action(remote);
        } catch (cause) {
          if (cause instanceof Failure || cause instanceof Uncertain) throw cause;
          throw new Error(
            "The Node did not confirm whether the joining settings changed. Review the current settings before trying again.",
          );
        }
        if (generation !== this.#generation)
          throw new Error(
            "The selected Node or page changed before the reply arrived. Review its joining settings before trying again.",
          );
      },
      undefined,
      { retry: () => this.#joiningMutation(key, action) },
    );
  }
  relays(urls: string[]) {
    this.#refresh?.abort();
    if (urls.length > MAX_RELAYS)
      return Promise.reject(new Error(`Choose at most ${MAX_RELAYS} relays.`));
    return this.#run(
      "relays",
      (remote) => setRelays(remote, urls),
      (relays) => ({ relays }),
    );
  }
  checkUpdate() {
    return this.#run(
      "update:check",
      (remote) => checkUpdate(remote),
      (update) => ({ update }),
    );
  }
  installUpdate(force: boolean): Promise<void> {
    this.#update({ running: false });
    // Installing an update is a slow operation: never cut it off with a short timeout.
    return this.#run(
      "update:install",
      (remote) => installUpdate(remote, force),
      (update) => ({ update }),
      { kind: "slow", confirmBusy: !force, retry: () => this.installUpdate(force) },
    );
  }
  dismissRunning() {
    this.#update({ running: false });
  }
  autoUpdate(enabled: boolean) {
    return this.#run(
      "update:auto",
      (remote) => setUpdateAutoCheck(remote, enabled),
      (update) => ({ update }),
    );
  }
  answerPairing(id: string, allow: boolean): Promise<void> {
    const remote = this.#require();
    return this.#commands.decide(
      this.#node,
      id,
      allow,
      (signal) => new AppCommands(withSignal(remote, signal)).answerPairing(id, allow),
      remote,
      () => this.answerPairing(id, allow),
    );
  }
  stopPairing(id: string) {
    this.#commands.stopWaiting(this.#node, id, "allow");
    this.#commands.stopWaiting(this.#node, id, "deny");
  }
  checkPairing(id: string) {
    return this.#commands.check(this.#node, id, this.#require());
  }
  abandonPairing(id: string) {
    return this.#commands.abandon(this.#node, id);
  }
}
