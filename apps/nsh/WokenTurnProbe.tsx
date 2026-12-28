import { create } from "@bufbuild/protobuf";
import {
  type Item,
  ItemSchema,
  SessionSchema,
  SessionState,
  ToolKind,
  type Turn,
  TurnSchema,
  TurnStatus,
  turnId,
} from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { SessionView } from "./src/views/SessionView.tsx";

const epoch = new Uint8Array([1]);
const say = (id: string, text: string) =>
  create(ItemSchema, { id, kind: { case: "agent", value: { text } } });
const ask = (id: string, text: string) =>
  create(ItemSchema, { id, kind: { case: "user", value: { text } } });
const call = (id: string) =>
  create(ItemSchema, {
    id,
    kind: {
      case: "toolCall",
      value: { callId: id, kind: ToolKind.READ, tool: "read", title: `${id}.ts` },
    },
  });
const result = (id: string) =>
  create(ItemSchema, {
    id: `${id}-out`,
    kind: { case: "toolResult", value: { callId: id, output: "ok" } },
  });
const turn = (n: bigint, start: bigint, end: bigint | undefined, woken = false) =>
  create(TurnSchema, {
    id: turnId(n),
    epoch,
    start,
    end,
    woken,
    startedMs: 1000n + start * 1000n,
    endedMs: end === undefined ? 0n : 1000n + end * 1000n,
    outcome: end === undefined ? undefined : { status: TurnStatus.COMPLETED },
  });

const first: Item[] = [
  ask("u1", "What did you find?"),
  call("c1"),
  result("c1"),
  say("a1", "FIRST ANSWER stays on screen."),
];

const second = [...first, call("c2"), result("c2"), say("a2", "SECOND ANSWER arrived later.")];
const at = (items: readonly Item[]): ReadonlyMap<string, bigint> =>
  new Map(items.map((item, i) => [item.id, BigInt(i)]));

mount(() => {
  let infoFormats = 0;
  const formatTime = Date.prototype.toLocaleTimeString;
  Date.prototype.toLocaleTimeString = function (
    this: Date,
    ...args: Parameters<Date["toLocaleTimeString"]>
  ): string {
    infoFormats++;
    void Storage.setItem("info-formats", String(infoFormats));
    return formatTime.apply(this, args);
  };
  cleanup(() => {
    Date.prototype.toLocaleTimeString = formatTime;
  });
  const items = signal<Item[]>(first);
  // The first answer is still only live, as history is read apart from it.
  const offsets = signal(at(first.slice(0, 3)));
  const live = signal<string[]>(["a1"]);
  const ended = turn(1n, 0n, 4n);
  // A turn taken from the agent's own files, before this session's.
  const outside = create(TurnSchema, {
    id: "x0000000000000001",
    epoch,
    external: true,
    startedMs: 500n,
    endedMs: 600n,
  });
  const list = (...more: Turn[]) => [
    ...(more[0]?.id === ended.id ? [] : [ended]),
    ...more,
    outside,
  ];
  const records = signal<Turn[]>(list());
  const running = signal(false);
  const turns = signal(1n);
  // Each part comes from the Node on its own and is drawn on its own.
  const steps: Record<string, () => void> = {
    unended: () => records.set(list(turn(1n, 0n, undefined))),
    state: () => {
      turns.set(2n);
      running.set(true);
    },
    record: () => records.set(list(turn(2n, 4n, undefined, true))),
    work: () => {
      items.set(second.slice(0, 5));
      live.set(["a1", "c2"]);
    },
    answer: () => {
      items.set(second);
      live.set(["a1", "c2", "c2-out", "a2"]);
    },
    end: () => records.set(list(turn(2n, 4n, 7n, true))),
    empty: () => records.set(list(turn(2n, 4n, 4n, true))),
    idle: () => running.set(false),
    history: () => {
      offsets.set(at(second));
      live.set([]);
    },
  };
  return (
    <Window id="woken-turn" title="Woken turn" defaultSize={{ width: 800, height: 700 }}>
      <View style={{ flex: 1 }}>
        <View style={{ flexDirection: "row", gap: 8 }}>
          {Object.entries(steps).map(([name, step]) => (
            <Button testID={name} onPress={step}>
              {name}
            </Button>
          ))}
        </View>
        <SessionView
          sessionKey="net/node/sess-1"
          items={items()}
          session={create(SessionSchema, {
            id: "sess-1",
            turns: turns(),
            state: running() ? SessionState.RUNNING : SessionState.IDLE,
          })}
          liveIds={live()}
          requests={[]}
          running={running()}
          connected
          moreHistory={false}
          loadingHistory={false}
          historyLimited={false}
          onLoadEarlier={() => undefined}
          turnRecords={records()}
          itemOffsets={offsets()}
          transcriptEpoch={epoch}
          transcriptBase={0n}
        />
      </View>
    </Window>
  );
});
