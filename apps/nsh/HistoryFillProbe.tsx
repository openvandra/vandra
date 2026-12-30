import "./src/runtime/message-channel.ts";
import { create, toBinary } from "@bufbuild/protobuf";
import { KeptDevice, memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type LogRange, type Remote, State } from "@openvandra/keywire/state";
import {
  AGENTS,
  AgentSchema,
  type Item,
  ItemSchema,
  LiveEntrySchema,
  liveLog,
  SESSIONS,
  SessionSchema,
  SessionState,
  SharedSchema,
  SharedSessionSchema,
  ShareLevel,
  type Turn,
  TurnSchema,
  transcriptLog,
  turnsCollection,
} from "@vandra/app";
import { Button, Text } from "agentui/native";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import { NativeGuest } from "./src/client/guest.ts";
import { hex } from "./src/client/outbox.ts";
import { Guest } from "./src/Guest.tsx";
import { languagePreference } from "./src/language.ts";
import { shareId } from "./src/shared/guestModel.ts";
import { snapshotView } from "./src/snapshot-view.ts";

const userItem = (id: string, text: string) =>
  create(ItemSchema, { id, kind: { case: "user", value: { text } } });
const agentItem = (id: string, text: string) =>
  create(ItemSchema, { id, kind: { case: "agent", value: { text } } });
const toolPair = (prefix: string, i: number): Item[] => [
  create(ItemSchema, {
    id: `${prefix}-tc-${i}`,
    kind: {
      case: "toolCall",
      value: { callId: `${prefix}-c-${i}`, tool: "bash", title: `step ${i}` },
    },
  }),
  create(ItemSchema, {
    id: `${prefix}-tr-${i}`,
    kind: { case: "toolResult", value: { callId: `${prefix}-c-${i}`, output: `ok ${i}` } },
  }),
];
const usageItem = (id: string) =>
  create(ItemSchema, { id, kind: { case: "usage", value: { input: 10n, output: 5n } } });
const encode = (item: Item) => toBinary(ItemSchema, item);

function makeEarlierTurns(prefix: string, count: number): Uint8Array[] {
  const out: Uint8Array[] = [];
  for (let i = 0; i < count; i++) {
    out.push(
      encode(userItem(`${prefix}-u-${i}`, `Earlier question ${i + 1}: checking project state.`)),
      encode(
        agentItem(
          `${prefix}-a-${i}`,
          `Earlier answer ${i + 1}: verified configuration, lint rules, and build artifacts across the workspace cleanly.`,
        ),
      ),
    );
  }
  return out;
}

function makeToolTailEntries(prefix: string, prompt: string, reply: string): Uint8Array[] {
  const out = makeEarlierTurns(`${prefix}-prev`, 16);
  out.push(encode(userItem(`${prefix}-last-u`, prompt)));
  // 110 tool pairs = 220 items so a single 100-item page cannot reach the turn start.
  for (let i = 0; i < 110; i++) {
    for (const item of toolPair(prefix, i)) out.push(encode(item));
  }
  out.push(encode(agentItem(`${prefix}-last-a`, reply)));
  return out;
}

function makeShortViewportEntries(): Uint8Array[] {
  const out = makeEarlierTurns("short-prev", 16);
  // Preceding collapsed turn has >200 items, followed by a 100-item last turn
  // that starts at a turn boundary (`short-last-u`) yet renders <200pt tall on a
  // 760pt viewport, so filling the viewport requires loading past both turns.
  out.push(encode(userItem("short-mid-u", "Quick intermediate check")));
  for (let i = 0; i < 109; i++) {
    for (const item of toolPair("short-mid", i)) out.push(encode(item));
  }
  out.push(encode(agentItem("short-mid-a", "Intermediate check passed.")));
  out.push(encode(userItem("short-last-u", "Quick final check")));
  for (let i = 0; i < 49; i++) {
    for (const item of toolPair("short", i)) out.push(encode(item));
  }
  out.push(encode(agentItem("short-last-a", "Looks good.")));
  return out;
}

function makeWokenTurnData(epoch: Uint8Array): { entries: Uint8Array[]; turns: Turn[] } {
  const earlier = makeEarlierTurns("woken-prev", 20);
  const start = BigInt(earlier.length);
  const wokenEntries: Uint8Array[] = [];
  for (let i = 0; i < 100; i++) {
    wokenEntries.push(
      encode(
        agentItem(
          `woken-a-${i}`,
          `Autonomous wake-up report #${i + 1}: scheduled check completed with healthy metrics across all workers.`,
        ),
      ),
    );
  }
  const entries = [...earlier, ...wokenEntries];
  const turns = [
    create(TurnSchema, {
      id: "t-woken",
      woken: true,
      epoch,
      start,
      end: BigInt(entries.length),
    }),
  ];
  return { entries, turns };
}

function makeLimitEntries(): Uint8Array[] {
  const out: Uint8Array[] = [encode(userItem("limit-u-0", "Very long run prompt"))];
  for (let i = 0; i < 1198; i++) out.push(encode(usageItem(`limit-usage-${i}`)));
  out.push(encode(agentItem("limit-a-last", "Final answer after huge run.")));
  return out;
}

function makeScrollAnchorEntries(): Uint8Array[] {
  return makeEarlierTurns("anchor", 70);
}

mount(() => {
  languagePreference.set("en");
  const ready = signal(false);
  const snap = signal<Snapshot>(new NativeClient().snapshot);
  const guestRef = signal<NativeGuest | undefined>(undefined);
  const clientRef = signal<NativeClient | undefined>(undefined);
  const showControls = signal(false);
  const statusText = signal("");

  let releaseHold: (() => void) | undefined;
  let allowRetry = false;
  let switchToSecond: (() => void) | undefined;

  const origKeptOpen = KeptDevice.open;
  const origStateOpen = State.open;

  cleanup(() => {
    void clientRef()?.close();
    guestRef()?.close();
    KeptDevice.open = origKeptOpen;
    State.open = origStateOpen;
  });

  const init = async () => {
    const scenario = (await Storage.getItem("scenario")) ?? "tool-tail";
    const reused = scenario === "guest-reconnect" || scenario === "main-reconnect";
    const growth = scenario === "main-growth" || scenario === "guest-growth";
    const handoff = growth || reused || scenario === "guest-handoff" || scenario === "main-handoff";
    showControls.set(
      handoff || ["switch-mid-load", "read-failure", "guest-reset"].includes(scenario),
    );
    const prompt = encode(userItem("handoff-prompt", "What did you find?"));
    const answer = agentItem(
      "reading-live",
      Array.from({ length: 68 }, (_, i) => `Answer sentence ${i}.`).join("\n\n"),
    );
    const initial = growth ? agentItem(answer.id, "Starting") : answer;
    const whole = (value: Item) =>
      toBinary(LiveEntrySchema, create(LiveEntrySchema, { change: { case: "whole", value } }));
    let replaceLive: ((item?: Item) => void) | undefined;

    const epoch1 = new Uint8Array([1]);
    const epoch2 = new Uint8Array([2]);
    const logs = new Map<string, { epoch: Uint8Array; entries: Uint8Array[] }>();
    const collections = new Map<
      string,
      Map<string, { id: string; version: bigint; data: Uint8Array; deleted: boolean }>
    >();
    let seq = 1n;
    const put = (collection: string, id: string, data: Uint8Array) => {
      let col = collections.get(collection);
      if (!col) {
        col = new Map();
        collections.set(collection, col);
      }
      col.set(id, { id, version: seq++, data, deleted: false });
    };

    let readCount = 0;
    let activeReads = 0;
    let maxConcurrent = 0;
    let readsByLog: Record<string, number> = {};
    const recordStats = (extra: Record<string, unknown> = {}) => {
      const c = clientRef();
      const g = guestRef();
      const payload = c
        ? {
            reads: readCount,
            maxConcurrent,
            readsByLog,
            base: c.snapshot.transcriptBase.toString(),
            itemCount: c.snapshot.items.length,
            firstId: c.snapshot.items[0]?.id ?? "",
            selected: c.snapshot.selected,
            error: c.snapshot.error,
            moreHistory: c.snapshot.moreHistory,
            loadingHistory: c.snapshot.loadingHistory,
            historyLimited: c.snapshot.historyLimited,
            ...extra,
          }
        : g
          ? {
              reads: readCount,
              maxConcurrent,
              readsByLog,
              base: g.transcript.base.toString(),
              itemCount: g.items.length,
              firstId: g.items[0]?.id ?? "",
              error: g.error,
              moreHistory: g.transcript.more,
              loadingHistory: g.transcript.loading,
              historyLimited: g.transcript.limited,
              ...extra,
            }
          : { reads: readCount, maxConcurrent, readsByLog, ...extra };
      void Storage.setItem("history-fill-stats", JSON.stringify(payload));
    };

    let state = "connected";
    const watchers = new Set<(state: string) => void>();
    const setState = (next: string) => {
      state = next;
      for (const fn of watchers) fn(state);
    };
    const remote = {
      get state() {
        return state;
      },
      watch(fn: (s: string) => void) {
        watchers.add(fn);
        fn(state);
        return () => watchers.delete(fn);
      },
      watchPending() {
        return () => {};
      },
      mirror(
        collection: string,
        onChange?: (changes: {
          upserted: { id: string; version: bigint; data: Uint8Array; deleted: boolean }[];
          removed: string[];
        }) => void,
      ) {
        const rows = new Map(collections.get(collection) ?? []);
        let synced = false;
        let closed = false;
        if (handoff && collection.endsWith("/live")) {
          replaceLive = (item) => {
            rows.clear();
            if (item)
              rows.set(item.id, { id: item.id, version: 2n, deleted: false, data: encode(item) });
            onChange?.({ upserted: [...rows.values()], removed: item ? [] : [answer.id] });
          };
        }
        const mirror = {
          get synced() {
            return synced;
          },
          get live() {
            return synced;
          },
          get size() {
            return rows.size;
          },
          get(id: string) {
            return rows.get(id);
          },
          rows() {
            return rows.values();
          },
          copy() {
            return undefined;
          },
          close() {
            closed = true;
          },
        };
        queueMicrotask(() => {
          if (closed) return;
          synced = true;
          onChange?.({ upserted: [...rows.values()], removed: [] });
        });
        return mirror;
      },
      log(
        name: string,
        handler: {
          reset?: (offset: bigint, epoch: Uint8Array) => void;
          entries: (offset: bigint, entries: Uint8Array[], synced: boolean) => void;
        },
        opts?: { tail?: number },
      ) {
        let closed = false;
        queueMicrotask(() => {
          if (closed) return;
          const entry = logs.get(name);
          if (!entry) {
            handler.reset?.(0n, epoch1);
            handler.entries(0n, [], true);
            return;
          }
          if (handoff && name === liveLog("s1")) {
            replaceLive = (item) => {
              handler.reset?.(0n, epoch1);
              handler.entries(0n, item ? [whole(item)] : [], true);
            };
          }
          if (handoff && (name === transcriptLog("s1") || name.endsWith("/transcript"))) {
            releaseHold = () => {
              if (reused) {
                setState("waiting");
                releaseHold = () => {
                  setState("connected");
                  replaceLive?.();
                  releaseHold = () => {
                    handler.reset?.(0n, epoch1);
                    handler.entries(0n, [prompt, encode(answer)], true);
                  };
                };
                return;
              }
              handler.reset?.(0n, epoch1);
              handler.entries(0n, [prompt], false);
              const drop = () => {
                replaceLive?.();
                releaseHold = () => handler.entries(1n, [encode(answer)], true);
              };
              if (growth) {
                replaceLive?.(answer);
                releaseHold = drop;
              } else drop();
            };
          }
          if (scenario === "guest-reset" && name.endsWith("/transcript")) {
            releaseHold = () => {
              handler.reset?.(0n, epoch1);
              handler.entries(0n, makeEarlierTurns("replacement", 35), true);
            };
          }
          const tail = opts?.tail ?? 100;
          const start = Math.max(0, entry.entries.length - tail);
          handler.reset?.(BigInt(start), entry.epoch);
          handler.entries(BigInt(start), entry.entries.slice(start), true);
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
        readCount++;
        readsByLog = { ...readsByLog, [name]: (readsByLog[name] ?? 0) + 1 };
        activeReads++;
        if (activeReads > maxConcurrent) maxConcurrent = activeReads;
        recordStats();
        try {
          if (scenario === "read-failure" && !allowRetry) {
            throw new Error("Synthetic history read failure");
          }
          if (scenario === "switch-mid-load" && name === transcriptLog("s1")) {
            await new Promise<void>((resolve) => {
              releaseHold = resolve;
            });
            throw new Error("Stale s1 read failed after switch");
          }
          const entry = logs.get(name);
          if (!entry) return { epoch, offset: 0n, entries: [] };
          const end = Number(before);
          const start = Math.max(0, end - limit);
          return {
            epoch: entry.epoch,
            offset: BigInt(start),
            entries: entry.entries.slice(start, end),
          };
        } finally {
          activeReads--;
          recordStats();
        }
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
      close() {},
    } as unknown as Remote;

    if (
      scenario === "guest-tool-tail" ||
      scenario === "guest-reset" ||
      scenario === "guest-handoff" ||
      scenario === "guest-reconnect" ||
      scenario === "guest-growth"
    ) {
      const shared = create(SharedSchema, {
        id: new Uint8Array([9, 8, 7, 6]),
        share: new Uint8Array([1]),
        reach: { network: new Uint8Array(32).fill(1), nodeKey: new Uint8Array(32).fill(2) },
        grant: {
          title: "Shared release verification",
          sharer: "sam",
          level: ShareLevel.VIEW,
          expiresMs: 0n,
        },
      });
      const sid = shareId(shared.id);
      logs.set(`share/${sid}/transcript`, {
        epoch: epoch1,
        entries: makeToolTailEntries(
          "guest",
          "Guest build prompt: verify all packages.",
          "Guest build reply: every check succeeded.",
        ),
      });
      if (handoff) {
        logs.set(`share/${sid}/transcript`, { epoch: epoch1, entries: [prompt] });
        put(`share/${sid}/live`, answer.id, encode(initial));
      }
      if (scenario === "guest-reset") {
        logs.set(`share/${sid}/transcript`, {
          epoch: epoch1,
          entries: makeEarlierTurns("initial", 30),
        });
      }
      put(
        `share/${sid}`,
        "session",
        toBinary(
          SharedSessionSchema,
          create(SharedSessionSchema, {
            title: "Shared release verification",
            sharer: "sam",
            level: ShareLevel.VIEW,
            expiresMs: 0n,
          }),
        ),
      );
      State.open = (async () =>
        ({
          guest: () => remote,
          close: async () => {},
        }) as never) as typeof State.open;
      const guest = new NativeGuest(shared, {
        keypair: { publicKey: new Uint8Array(32).fill(3) } as never,
      });
      guestRef.set(guest);
      guest.watch(() => recordStats());
      ready.set(true);
      await Storage.setItem("ready", "yes");
      return;
    }

    put(
      AGENTS,
      "fake",
      toBinary(
        AgentSchema,
        create(AgentSchema, {
          id: "fake",
          name: "Synthetic agent",
          models: [{ id: "sample-model", name: "Sample Model" }],
        }),
      ),
    );
    put(
      SESSIONS,
      "s1",
      toBinary(
        SessionSchema,
        create(SessionSchema, {
          id: "s1",
          agent: "fake",
          title: "Primary session",
          state: SessionState.IDLE,
          cwd: "/synthetic/project",
        }),
      ),
    );
    put(
      SESSIONS,
      "s2",
      toBinary(
        SessionSchema,
        create(SessionSchema, {
          id: "s2",
          agent: "fake",
          title: "Second session",
          state: SessionState.IDLE,
          cwd: "/synthetic/project",
        }),
      ),
    );

    if (scenario === "tool-tail" || scenario === "read-failure" || scenario === "switch-mid-load") {
      logs.set(transcriptLog("s1"), {
        epoch: epoch1,
        entries: makeToolTailEntries(
          "s1",
          "Summarize the build checks.",
          "All checks completed cleanly.",
        ),
      });
      logs.set(transcriptLog("s2"), {
        epoch: epoch2,
        entries: makeToolTailEntries(
          "s2",
          "Second session prompt.",
          "Second session reply finished.",
        ),
      });
    } else if (scenario === "short-viewport") {
      logs.set(transcriptLog("s1"), {
        epoch: epoch1,
        entries: makeShortViewportEntries(),
      });
    } else if (scenario === "woken-turn") {
      const data = makeWokenTurnData(epoch1);
      logs.set(transcriptLog("s1"), { epoch: epoch1, entries: data.entries });
      for (const turn of data.turns) {
        put(turnsCollection("s1"), turn.id, toBinary(TurnSchema, turn));
      }
    } else if (scenario === "hit-limit") {
      logs.set(transcriptLog("s1"), {
        epoch: epoch1,
        entries: makeLimitEntries(),
      });
    } else if (scenario === "scroll-anchor") {
      logs.set(transcriptLog("s1"), {
        epoch: epoch1,
        entries: makeScrollAnchorEntries(),
      });
    }

    if (handoff) {
      logs.set(transcriptLog("s1"), { epoch: epoch1, entries: [prompt] });
      logs.set(liveLog("s1"), { epoch: epoch1, entries: [whole(initial)] });
    }

    const key = new Uint8Array(32).fill(5);
    const keyHex = hex(key);
    const nodeId = new Uint8Array(32).fill(6);
    Object.assign(KeptDevice, {
      open: async () => ({
        network: new Uint8Array(32).fill(1),
        node: key,
        url: undefined,
        keypair: { publicKey: new Uint8Array(32).fill(2) },
        roster: {
          owners: () => [
            {
              noiseKey: key,
              nodeId,
              name: "Node",
              meta: new TextEncoder().encode("macos"),
              relays: [],
              conflict: false,
            },
          ],
          admitted: (k: Uint8Array) => (hex(k) === keyHex ? { name: "Node" } : undefined),
          networkName: () => "Net",
        },
        watchRoster: () => () => {},
        client: () => ({
          watch: (fn: (peers: unknown[]) => void) => {
            fn([{ key, rtt: 10 }]);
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
        node: () => remote,
        close: async () => {},
      }),
    });

    const client = new NativeClient(memoryDeviceStore());
    clientRef.set(client);
    client.watch((next) => {
      snap.set(next);
      recordStats();
    });
    switchToSecond = () => {
      client.open("s2");
      statusText.set("switched-s2");
    };

    await client.restore();
    client.open("s1");
    ready.set(true);
    await Storage.setItem("ready", "yes");
  };
  void init().catch((cause) => Storage.setItem("probe-error", String(cause)));

  const view = snapshotView(snap);

  return (
    <Window id="history-fill-probe" title="History fill probe">
      <View class="flex-1 min-h-0 bg-background">
        <If when={showControls()}>
          <View class="shrink-0 flex-row items-center gap-2 px-3 py-2 border-b border-border">
            <Button
              testID="switch-s2"
              size="sm"
              variant="outline"
              onPress={() => switchToSecond?.()}
            >
              Switch S2
            </Button>
            <Button
              testID="release-hold"
              size="sm"
              variant="outline"
              onPress={() => {
                releaseHold?.();
                statusText.set("released");
              }}
            >
              Release Hold
            </Button>
            <Button
              testID="allow-retry"
              size="sm"
              variant="outline"
              onPress={() => {
                allowRetry = true;
                statusText.set("retry-allowed");
              }}
            >
              Allow Retry
            </Button>
            <Text size="xs" tone="muted">
              {statusText()}
            </Text>
          </View>
        </If>
        <View class="flex-1 min-h-0">
          <If when={ready() && guestRef()}>
            <Guest guest={guestRef()!} onBack={() => {}} />
          </If>
          <If when={ready() && clientRef() && view.selected}>
            <Each of={[view.selected]} key={(id) => id}>
              {() => <Conversation client={clientRef()!} snapshot={view} />}
            </Each>
          </If>
        </View>
      </View>
    </Window>
  );
});
