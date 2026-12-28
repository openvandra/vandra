import "./src/runtime/message-channel.ts";
import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import {
  type LogRange,
  type Remote,
  type Row,
  type RowChanges,
  State,
} from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  type Item,
  ItemSchema,
  PROJECTS,
  ProjectSchema,
  SESSIONS,
  SessionSchema,
  SessionState,
  sessionUri,
  transcriptLog,
} from "@vandra/app";
import { Button, Text } from "agentui/native";
import { cleanup, mount, Storage, View } from "nsh";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { hex } from "./src/client/outbox.ts";
import { languagePreference } from "./src/language.ts";
import { NativeApp } from "./src/NativeApp.tsx";

const makeKey = (seed: number) => Uint8Array.from({ length: 32 }, (_, i) => (seed + i) & 255);
const encodeItem = (item: Item) => toBinary(ItemSchema, item);

function makeTurns(prefix: string, count: number): Uint8Array[] {
  const out: Uint8Array[] = [];
  for (let i = 0; i < count; i++) {
    out.push(
      encodeItem(
        create(ItemSchema, {
          id: `${prefix}-u-${i}`,
          kind: { case: "user", value: { text: `${prefix} question ${i + 1}` } },
        }),
      ),
      encodeItem(
        create(ItemSchema, {
          id: `${prefix}-a-${i}`,
          kind: {
            case: "agent",
            value: {
              text: `${prefix} answer ${i + 1}: verified workspace details and rendered output cleanly across all panes.`,
            },
          },
        }),
      ),
    );
  }
  return out;
}

class ProbeNode {
  readonly noiseKey: Uint8Array<ArrayBuffer>;
  readonly nodeId: Uint8Array<ArrayBuffer>;
  readonly keyHex: string;
  readonly collections = new Map<string, Map<string, Row>>();
  readonly logs = new Map<string, { epoch: Uint8Array; entries: Uint8Array[] }>();
  readonly remote: Remote;

  replaceTail?: () => void;
  silent = false;
  hangEarlier = false;
  #seq = 1n;
  #state: "connected" | "waiting" | "closed" = "connected";
  #watchers = new Set<(state: string) => void>();
  #mirrors = new Set<{
    collection: string;
    closed: boolean;
    synced: boolean;
    onChange?: (changes: RowChanges) => void;
  }>();

  constructor(
    seed: number,
    readonly name: string,
  ) {
    this.noiseKey = makeKey(seed);
    this.nodeId = makeKey(seed + 100).slice(0, 16);
    this.keyHex = hex(this.noiseKey);
    this.put(
      AGENTS,
      "claude",
      toBinary(AgentSchema, create(AgentSchema, { id: "claude", name: "Claude", fork: true })),
    );
    this.put(
      PROJECTS,
      `/work/sam/code/${name}`,
      toBinary(ProjectSchema, create(ProjectSchema, { path: `/work/sam/code/${name}` })),
    );

    const self = this;
    this.remote = {
      get state() {
        return self.#state;
      },
      get key() {
        return self.noiseKey;
      },
      watch(fn: (state: string) => void) {
        self.#watchers.add(fn);
        fn(self.#state);
        return () => self.#watchers.delete(fn);
      },
      watchPending: () => () => {},
      mirror(collection: string, onChange?: (changes: RowChanges) => void) {
        const entry = { collection, closed: false, synced: false, onChange };
        self.#mirrors.add(entry);
        const rows = () => self.collections.get(collection) ?? new Map<string, Row>();
        queueMicrotask(() => {
          if (entry.closed || self.silent || self.#state !== "connected") return;
          entry.synced = true;
          onChange?.({ upserted: [...rows().values()], removed: [] });
        });
        return {
          get synced() {
            return entry.synced;
          },
          get live() {
            return entry.synced;
          },
          get size() {
            return rows().size;
          },
          get(id: string) {
            return rows().get(id);
          },
          rows() {
            return rows().values();
          },
          copy: () => undefined,
          close() {
            entry.closed = true;
            self.#mirrors.delete(entry);
          },
        };
      },
      log(
        name: string,
        handler: {
          reset?: (offset: bigint, epoch: Uint8Array) => void;
          entries: (offset: bigint, entries: Uint8Array[], synced: boolean) => void;
        },
        opts?: { tail?: number; from?: { epoch: Uint8Array; offset: bigint } },
      ) {
        let closed = false;
        if (name === transcriptLog("sess-a")) {
          self.replaceTail = () => {
            if (closed) return;
            const stored = self.logs.get(name)!;
            stored.entries.push(...makeTurns("Later", 80));
            const tail = stored.entries.slice(-100);
            const offset = BigInt(stored.entries.length - tail.length);
            handler.reset?.(offset, stored.epoch);
            handler.entries(offset, tail, true);
          };
        }
        queueMicrotask(() => {
          if (closed || self.silent || self.#state !== "connected") return;
          const stored = self.logs.get(name);
          if (!stored) {
            handler.reset?.(0n, new Uint8Array([1]));
            handler.entries(0n, [], true);
            return;
          }
          const tail = opts?.tail ?? 100;
          const sameEpoch =
            opts?.from &&
            opts.from.epoch.length === stored.epoch.length &&
            opts.from.epoch.every((b, i) => b === stored.epoch[i]);
          if (sameEpoch && opts?.from) {
            const fromOffset = Number(opts.from.offset);
            if (fromOffset >= 0 && fromOffset <= stored.entries.length) {
              const delta = stored.entries.slice(fromOffset);
              if (delta.length <= tail) {
                handler.entries(opts.from.offset, delta, true);
                return;
              }
            }
          }
          const start = Math.max(0, stored.entries.length - tail);
          handler.reset?.(BigInt(start), stored.epoch);
          handler.entries(BigInt(start), stored.entries.slice(start), true);
        });
        return {
          close() {
            closed = true;
          },
        };
      },
      async readLog(
        name: string,
        epoch: Uint8Array,
        before: bigint,
        limit: number,
      ): Promise<LogRange> {
        if (self.hangEarlier || self.silent) return new Promise<LogRange>(() => {});
        const stored = self.logs.get(name);
        if (!stored) return { epoch, offset: 0n, entries: [] };
        const end = Number(before);
        const start = Math.max(0, end - limit);
        return {
          epoch: stored.epoch,
          offset: BigInt(start),
          entries: stored.entries.slice(start, end),
        };
      },
      query: async () => new Uint8Array(),
      command: async () => ({ accepted: true, result: new Uint8Array() }),
      openChannel: async () => ({
        async send() {},
        recv: () => new Promise<Uint8Array | null>(() => {}),
        abandon() {},
      }),
      outcome: async () => ({ state: "unknown" as const, message: "" }),
      withdraw() {},
      close() {
        self.setState("closed");
      },
    } as unknown as Remote;
  }

  setState(next: "connected" | "waiting" | "closed") {
    if (this.#state === next) return;
    this.#state = next;
    for (const watcher of [...this.#watchers]) watcher(next);
  }

  put(collection: string, id: string, data: Uint8Array) {
    let col = this.collections.get(collection);
    if (!col) {
      col = new Map();
      this.collections.set(collection, col);
    }
    const row: Row = { id, version: this.#seq++, data, deleted: false };
    col.set(id, row);
    for (const m of this.#mirrors) {
      if (!m.closed && m.collection === collection && m.synced) {
        m.onChange?.({ upserted: [row], removed: [] });
      }
    }
  }

  addSession(id: string, title: string, entries: Uint8Array[], epoch = new Uint8Array([1])) {
    const now = BigInt(Date.now());
    this.put(
      SESSIONS,
      id,
      toBinary(
        SessionSchema,
        create(SessionSchema, {
          id,
          title,
          agent: "claude",
          cwd: `/work/sam/code/${this.name}`,
          state: SessionState.IDLE,
          createdMs: now,
          activeMs: now,
        }),
      ),
    );
    this.logs.set(transcriptLog(id), { epoch, entries });
  }
}

mount(() => {
  languagePreference.set("en");
  const node0 = new ProbeNode(21, "studio");
  node0.addSession("sess-a", "Alpha conversation", makeTurns("Alpha", 70));
  node0.addSession("sess-b", "Beta conversation", makeTurns("Beta", 10));
  node0.addSession("sess-c", "Gamma conversation", makeTurns("Gamma", 10));

  const node1 = new ProbeNode(22, "linux-box");
  node1.addSession("sess-m2", "Remote conversation", makeTurns("Remote", 10));

  void Storage.setItem("remote-key", node1.keyHex);
  const nodes = [node0, node1];
  const origState = State.open;
  const origKept = KeptDevice.open;
  const networkId = makeKey(91);
  const keypair = { publicKey: makeKey(92) };

  Object.assign(KeptDevice, {
    open: async () => ({
      node: node0.noiseKey,
      network: networkId,
      url: undefined,
      keypair,
      roster: {
        owners: () =>
          nodes.map((n) => ({
            noiseKey: n.noiseKey,
            nodeId: n.nodeId,
            name: n.name,
            meta: new TextEncoder().encode("linux"),
            relays: [],
            conflict: false,
          })),
        admitted: (noiseKey: Uint8Array) => {
          const found = nodes.find((n) => hex(n.noiseKey) === hex(noiseKey));
          return found ? { name: found.name } : undefined;
        },
        networkName: () => "Synthetic",
      },
      watchRoster: () => () => {},
      client: () => ({
        watch: (fn: (peers: unknown[]) => void) => {
          fn(nodes.map((n) => ({ key: n.noiseKey, rtt: 10 })));
          return () => {};
        },
        connect: async () => {},
        close: () => {},
      }),
    }),
  });
  Object.assign(State, {
    open: async () => ({
      extension: () => ({}),
      node: (noiseKey: Uint8Array) => {
        const key = hex(noiseKey);
        return nodes.find((n) => n.keyHex === key)!.remote;
      },
      close: async () => {},
    }),
  });

  const client = new NativeClient(memoryDeviceStore(), undefined, {
    earlierTimeoutMs: 300,
  } as never);

  let conversationUnmounts = 0;
  const origWantWrites = client.wantWrites.bind(client);
  client.wantWrites = (source: string, wanted: boolean) => {
    if (source === "router" && !wanted) {
      conversationUnmounts++;
      void Storage.setItem("conversation-unmounts", String(conversationUnmounts));
    }
    origWantWrites(source, wanted);
  };

  const pendingForks = new Map<
    string,
    { resolve: (id: string) => void; reject: (err: Error) => void }
  >();
  client.fork = (_itemId: string, _originNode?: string) => {
    const sid = client.snapshot.selected;
    return new Promise<string>((resolve, reject) => {
      pendingForks.set(sid, { resolve, reject });
      void Storage.setItem(`fork-started:${sid}`, "yes");
    });
  };

  const stopWatch = client.watch((snap) => {
    void Storage.setItem(
      "switch-stats",
      JSON.stringify({
        phase: snap.phase,
        connected: snap.connected,
        nodeId: snap.nodeId,
        selected: snap.selected,
        catchingUp: snap.catchingUp,
        itemCount: snap.items.length,
        firstId: snap.items[0]?.id ?? "",
        base: snap.transcriptBase.toString(),
        moreHistory: snap.moreHistory,
        loadingHistory: snap.loadingHistory,
        sessions: snap.sessions.length,
        error: snap.error,
      }),
    );
    if (snap.phase === "paired" && snap.connected && snap.sessionsReady) {
      void Storage.setItem("ready", "yes");
    }
  });

  cleanup(() => {
    stopWatch();
    void client.close();
    State.open = origState;
    KeptDevice.open = origKept;
  });

  const linkedId = "fausukzmfuxc6mbrgiztinjwg4";
  void Storage.getItem("links").then((links) => {
    if (links) {
      const id = linkedId;
      const here = sessionUri(networkId, hex(node0.nodeId), id);
      const there = sessionUri(networkId, hex(node1.nodeId), id);
      const away = sessionUri(makeKey(9), hex(node0.nodeId), id);
      const missing = sessionUri(networkId, hex(node0.nodeId), "a".repeat(26));
      node0.addSession(id, "Field notes", makeTurns("Field", 1));
      node1.addSession(id, "Travel notes", makeTurns("Travel", 1));
      node0.addSession("links", "Reading list", [
        encodeItem(
          create(ItemSchema, {
            id: "guide",
            kind: {
              case: "agent",
              value: {
                text: [
                  `See [the map](${here}) and [the route](${there}).`,
                  `Compare ${here} with \`${there}\`.`,
                  `[Elsewhere](${away}) and [Missing](${missing}).`,
                  "[Join](vandra://app) [Invalid](vandra://networks/bad)",
                ].join("\n\n"),
              },
            },
          }),
        ),
      ]);
    }
    return client.restore();
  });

  return (
    <Window id="main" title="Switch Probe" defaultSize={{ width: 1100, height: 760 }}>
      <View class="flex-1 min-h-0">
        <View class="flex-row items-center gap-2 px-2 py-1 border-b border-border">
          <Button
            testID="probe-rename"
            size="sm"
            variant="outline"
            onPress={() => node0.addSession(linkedId, "New field notes", makeTurns("Field", 1))}
          >
            Rename
          </Button>
          <Button
            testID="probe-silent"
            size="sm"
            variant="outline"
            onPress={() => {
              node0.silent = true;
              node1.silent = true;
              void Storage.setItem("node-mode", "silent");
            }}
          >
            <Text>Silent</Text>
          </Button>
          <Button
            testID="probe-disconnect"
            size="sm"
            variant="outline"
            onPress={() => {
              node0.setState("waiting");
              void Storage.setItem("node-mode", "disconnected");
            }}
          >
            <Text>Disconnect</Text>
          </Button>
          <Button
            testID="probe-reconnect"
            size="sm"
            variant="outline"
            onPress={() => {
              node0.setState("connected");
              node0.replaceTail?.();
            }}
          >
            <Text>Reconnect</Text>
          </Button>
          <Button
            testID="probe-hang-earlier"
            size="sm"
            variant="outline"
            onPress={() => {
              node0.hangEarlier = true;
              void Storage.setItem("earlier-mode", "hang");
            }}
          >
            <Text>Hang earlier</Text>
          </Button>
          <Button
            testID="probe-allow-earlier"
            size="sm"
            variant="outline"
            onPress={() => {
              node0.hangEarlier = false;
              void Storage.setItem("earlier-mode", "allow");
            }}
          >
            <Text>Allow earlier</Text>
          </Button>
          <Button
            testID="probe-reject-fork-a"
            size="sm"
            variant="outline"
            onPress={() => {
              const pending = pendingForks.get("sess-a");
              pendingForks.delete("sess-a");
              pending?.reject(new Error("Synthetic fork failure on A"));
              void Storage.setItem("fork-rejected:sess-a", "yes");
            }}
          >
            <Text>Reject fork A</Text>
          </Button>
          <Button
            testID="probe-resolve-fork-b"
            size="sm"
            variant="outline"
            onPress={() => {
              const pending = pendingForks.get("sess-b");
              pendingForks.delete("sess-b");
              pending?.resolve("");
              void Storage.setItem("fork-resolved:sess-b", "yes");
            }}
          >
            <Text>Resolve fork B</Text>
          </Button>
        </View>
        <View class="flex-1 min-h-0">
          <NativeApp client={client} />
        </View>
      </View>
    </Window>
  );
});
