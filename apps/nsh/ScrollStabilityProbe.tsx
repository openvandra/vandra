import { create } from "@bufbuild/protobuf";
import { FileChangeKind, type Item, ItemSchema, ToolKind } from "@vandra/app";
import { Button, Text } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import type { ScrollPosition } from "./src/client/session-cache.ts";
import { SessionView } from "./src/views/SessionView.tsx";

type FrameEntry = {
  atEnd: boolean;
  id?: string;
  offset?: number;
};

function makeTurns(fromTurn: number, count: number): Item[] {
  const out: Item[] = [];
  for (let i = fromTurn; i < fromTurn + count; i++) {
    out.push(
      create(ItemSchema, {
        id: `u-${i}`,
        kind: {
          case: "user",
          value: { text: `Prompt ${i}: inspecting transcript scroll stability.` },
        },
      }),
      create(ItemSchema, {
        id: `a-${i}`,
        kind: {
          case: "agent",
          value: {
            text: `Reply ${i}: ${"synthetic detail line for reading stability. ".repeat(5)}`,
          },
        },
      }),
    );
  }
  return out;
}

function makeMidTurnTail(fromTurn: number, count: number): Item[] {
  // Starts with a tool call (not a turn boundary) so decideHistoryFill triggers auto loadEarlier.
  const head = [
    create(ItemSchema, {
      id: `tc-${fromTurn - 1}`,
      kind: {
        case: "toolCall",
        value: { callId: `call-${fromTurn - 1}`, kind: ToolKind.READ, tool: "read", title: "a.ts" },
      },
    }),
    create(ItemSchema, {
      id: `tr-${fromTurn - 1}`,
      kind: {
        case: "toolResult",
        value: { callId: `call-${fromTurn - 1}`, output: "read ok" },
      },
    }),
  ];
  return [...head, ...makeTurns(fromTurn, count)];
}

function makeOffsets(items: readonly Item[], base: bigint): ReadonlyMap<string, bigint> {
  return new Map(items.map((item, i) => [item.id, base + BigInt(i)]));
}

function paragraphs(id: string): Item {
  const text = Array.from({ length: 54 }, (_, i) => `${id} sentence ${i}.`).join("\n\n");
  return create(ItemSchema, { id, kind: { case: "agent", value: { text } } });
}

mount(() => {
  const session = signal("first");
  const catchingUp = signal(false);
  const saved = signal<ScrollPosition | undefined>(undefined);
  const schedule = globalThis.requestAnimationFrame;
  const frames: Parameters<typeof requestAnimationFrame>[0][] = [];
  const holdFrames = () => {
    globalThis.requestAnimationFrame = (callback) => frames.push(callback);
  };
  const releaseFrames = () => {
    globalThis.requestAnimationFrame = schedule;
    for (const callback of frames.splice(0)) schedule(callback);
  };
  const epoch = signal(new Uint8Array([1]));
  const base = signal(100n);
  const revision = signal(0);
  const items = signal<Item[]>(makeTurns(50, 20));
  const moreHistory = signal(false);
  const loadingHistory = signal(false);
  const running = signal(true);
  const liveIds = signal<string[]>(["a-69"]);
  const followLog: FrameEntry[] = [];
  const lastPos = signal<ScrollPosition | undefined>(undefined);
  const followState = signal(true);
  const earlierCalls = signal(0);
  const earlierPending = signal(false);
  let resolveEarlier: ((ok: boolean) => void) | undefined;

  const publish = () => {
    void Storage.setItem(
      "stability-log",
      JSON.stringify({
        follow: followState(),
        lastPos: lastPos(),
        earlierCalls: earlierCalls(),
        earlierPending: earlierPending(),
        frames: followLog.slice(-40),
      }),
    );
  };

  const resetToMidTurn = () => {
    followLog.length = 0;
    const next = makeMidTurnTail(50, 18);
    base.set(100n);
    items.set(next);
    moreHistory.set(true);
    running.set(false);
    liveIds.set([]);
    publish();
  };

  const onLoadEarlier = () => {
    earlierCalls.set(earlierCalls() + 1);
    earlierPending.set(true);
    loadingHistory.set(true);
    publish();
    return new Promise<boolean>((resolve) => {
      resolveEarlier = (ok: boolean) => {
        if (ok) {
          const prepended =
            items()[0]?.id === "Visible"
              ? [makeTurns(49, 1)[0], paragraphs("Earlier")]
              : makeTurns(40, 10);
          const next = [...prepended, ...items()];
          base.set(base() - BigInt(prepended.length));
          items.set(next);
          moreHistory.set(false);
        }
        loadingHistory.set(false);
        earlierPending.set(false);
        publish();
        resolve(ok);
      };
    });
  };

  const finishEarlier = () => {
    const fn = resolveEarlier;
    resolveEarlier = undefined;
    fn?.(true);
  };

  const streamChunk = () => {
    const list = items();
    const last = list[list.length - 1];
    if (last?.kind.case !== "agent") return;
    const filler = "synthetic streaming output line. ".repeat(8);
    const extra = `\n\nStreamed section ${followLog.length}: ${filler}`;
    const updated = create(ItemSchema, {
      id: last.id,
      kind: {
        case: "agent",
        value: { text: `${last.kind.value.text}${extra}` },
      },
    });
    items.set([...list.slice(0, -1), updated]);
    liveIds.set([last.id]);
    publish();
  };

  const finishTurn = () => {
    running.set(false);
    liveIds.set([]);
    publish();
  };

  const resetSameEpochForward = () => {
    // Simulates reconnect reset (same epoch [1]) where client fell behind tail=100:
    // old window 50..69 is completely replaced by 70..89.
    const next = makeTurns(70, 20);
    revision.set(revision() + 1);
    base.set(240n);
    items.set(next);
    moreHistory.set(false);
    running.set(true);
    liveIds.set(["a-89"]);
    publish();
  };

  const resetSameEpochOverlap = () => {
    // Simulates reconnect reset where the reader's row (e.g. u-60) still exists in 56..75.
    const next = makeTurns(56, 20);
    revision.set(revision() + 1);
    base.set(112n);
    items.set(next);
    moreHistory.set(true);
    running.set(true);
    liveIds.set(["a-75"]);
    publish();
  };

  const clearFrames = () => {
    followLog.length = 0;
    publish();
  };

  return (
    <Window id="scroll-stability-probe" title="Scroll stability probe">
      <View class="flex-1 min-h-0 bg-background">
        <View class="flex-row flex-wrap items-center gap-1 px-2 py-1 border-b border-border">
          <Button testID="setup-midturn" size="sm" variant="outline" onPress={resetToMidTurn}>
            MidTurn
          </Button>
          <Button testID="finish-earlier" size="sm" variant="outline" onPress={finishEarlier}>
            FinishEarlier
          </Button>
          <Button testID="stream-chunk" size="sm" variant="outline" onPress={streamChunk}>
            Stream
          </Button>
          <Button testID="finish-turn" size="sm" variant="outline" onPress={finishTurn}>
            FinishTurn
          </Button>
          <Button
            testID="reset-forward"
            size="sm"
            variant="outline"
            onPress={resetSameEpochForward}
          >
            ResetForward
          </Button>
          <Button
            testID="reset-overlap"
            size="sm"
            variant="outline"
            onPress={resetSameEpochOverlap}
          >
            ResetOverlap
          </Button>
          <Button testID="clear-frames" size="sm" variant="outline" onPress={clearFrames}>
            Clear
          </Button>
          <Button
            testID="partial"
            size="sm"
            onPress={() => {
              catchingUp.set(true);
              revision.set(revision() + 1);
              items.set(makeTurns(30, 20));
            }}
          >
            Partial
          </Button>
          <Button
            testID="sync"
            size="sm"
            onPress={() => {
              items.set(makeTurns(30, 60));
              catchingUp.set(false);
            }}
          >
            Sync
          </Button>
          <Button
            testID="cached"
            size="sm"
            onPress={() => {
              holdFrames();
              saved.set({ atEnd: false, id: "u-110", offset: 12 });
              session.set("second");
              items.set(makeTurns(100, 30));
            }}
          >
            Cached
          </Button>
          <Button
            testID="cached-reset"
            size="sm"
            onPress={() => {
              revision.set(revision() + 1);
              items.set(makeTurns(102, 30));
            }}
          >
            Replay
          </Button>
          <Button
            testID="hold-reset"
            size="sm"
            onPress={() => {
              holdFrames();
              resetSameEpochForward();
            }}
          >
            Hold
          </Button>
          <Button testID="release" size="sm" onPress={releaseFrames}>
            Release
          </Button>
          <Button
            testID="long"
            size="sm"
            onPress={() => {
              items.set([paragraphs("Visible"), ...makeTurns(50, 9)]);
              running.set(false);
              liveIds.set([]);
              moreHistory.set(true);
            }}
          >
            Long
          </Button>
          <Button
            testID="long-reset"
            size="sm"
            onPress={() => {
              revision.set(revision() + 1);
              items.set([makeTurns(49, 1)[0], paragraphs("Earlier"), ...items()]);
              moreHistory.set(false);
              loadingHistory.set(false);
            }}
          >
            Replace
          </Button>
          <Button
            testID="waiting"
            size="sm"
            onPress={() => {
              catchingUp.set(true);
              resetSameEpochForward();
            }}
          >
            Wait
          </Button>
          <Button testID="settled" size="sm" onPress={() => catchingUp.set(false)}>
            Settle
          </Button>
          <Button
            testID="files"
            size="sm"
            onPress={() => {
              running.set(false);
              liveIds.set([]);
              items.set([
                create(ItemSchema, {
                  id: "edit",
                  kind: {
                    case: "toolCall",
                    value: {
                      callId: "files",
                      tool: "edit",
                      kind: ToolKind.EDIT,
                      changes: ["one.ts", "two.ts"].map((path) => ({
                        kind: FileChangeKind.ADD,
                        path,
                        diff: "one\ntwo\nthree\nfour\nfive\n",
                      })),
                    },
                  },
                }),
                create(ItemSchema, {
                  id: "result",
                  kind: { case: "toolResult", value: { callId: "files", output: "Updated" } },
                }),
                ...makeTurns(50, 12),
              ]);
            }}
          >
            Files
          </Button>
          <Button
            testID="replay-files"
            size="sm"
            onPress={() => {
              items.set([...items()]);
              revision.set(revision() + 1);
            }}
          >
            Reopen
          </Button>
          <Button
            testID="cached-file"
            size="sm"
            onPress={() => {
              saved.set({
                atEnd: false,
                id: "edit",
                offset: 220,
                itemId: "edit",
                item: { id: "edit:1", offset: 800 },
              });
              session.set("cached");
            }}
          >
            Cached
          </Button>
          <Text testID="probe-status" size="xs" tone="muted">
            {followState() ? "at-end" : "scrolled-up"}
          </Text>
        </View>
        <View class="flex-1 min-h-0">
          <SessionView
            sessionKey={session()}
            savedScrollPosition={saved()}
            catchingUp={catchingUp()}
            transcriptEpoch={epoch()}
            transcriptBase={base()}
            transcriptRevision={revision()}
            itemOffsets={makeOffsets(items(), base())}
            items={items()}
            liveIds={liveIds()}
            requests={[]}
            running={running()}
            connected
            moreHistory={moreHistory()}
            loadingHistory={loadingHistory()}
            historyLimited={false}
            onLoadEarlier={onLoadEarlier}
            onScrollPositionChange={(pos) => {
              lastPos.set(pos);
              followLog.push(
                pos.atEnd ? { atEnd: true } : { atEnd: false, id: pos.id, offset: pos.offset },
              );
              publish();
            }}
            onFollowChange={(end) => {
              followState.set(end);
              publish();
            }}
          />
        </View>
      </View>
    </Window>
  );
});
