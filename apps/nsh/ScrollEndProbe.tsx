import { create } from "@bufbuild/protobuf";
import { type Item, ItemSchema, type Request, RequestSchema } from "@vandra/app";
import {
  AgentAppColumn,
  AgentAppDock,
  Button,
  Composer,
  ComposerEditor,
  ComposerToolbar,
  Text,
} from "agentui/native";
import { mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { SessionView } from "./src/views/SessionView.tsx";

function seedItems(count: number): Item[] {
  const out: Item[] = [];
  for (let i = 0; i < count; i++) {
    out.push(
      create(ItemSchema, {
        id: `u-${i}`,
        kind: {
          case: "user",
          value: { text: `User turn ${i + 1}: checking scroll behavior on long transcripts.` },
        },
      }),
      create(ItemSchema, {
        id: `a-${i}`,
        kind: {
          case: "agent",
          value: {
            text: `${`Synthetic reply ${i + 1}. `.repeat(4)}Final line of this message.`,
          },
        },
      }),
    );
  }
  return out;
}

mount(() => {
  const items = signal<Item[]>(seedItems(16));
  const running = signal(true);
  const requests = signal<Request[]>([]);
  const atEnd = signal(true);
  const streamCount = signal(0);

  const streamMore = () => {
    const n = streamCount() + 1;
    streamCount.set(n);
    const list = items();
    const last = list[list.length - 1];
    if (last?.kind.case === "agent") {
      const updated = create(ItemSchema, {
        id: last.id,
        kind: {
          case: "agent",
          value: {
            text: `${last.kind.value.text}\n\nStreamed paragraph ${n}: more synthetic output arriving live.`,
          },
        },
      });
      items.set([...list.slice(0, -1), updated]);
    }
  };

  const appendTurn = () => {
    const idx = items().length;
    items.set([
      ...items(),
      create(ItemSchema, {
        id: `a-extra-${idx}`,
        kind: {
          case: "agent",
          value: { text: `Latest appended synthetic reply #${idx}.` },
        },
      }),
    ]);
  };

  const toggleQuestion = () => {
    if (requests().length) {
      requests.set([]);
      return;
    }
    requests.set([
      create(RequestSchema, {
        id: "req-q-1",
        sessionId: "sess-1",
        kind: {
          case: "questions",
          value: {
            questions: [{ id: "q1", header: "Plan" }],
          },
        },
      }),
    ]);
  };

  return (
    <Window id="scroll-end-probe" title="Scroll end probe">
      <View class="flex-1 min-h-0 bg-background">
        <View class="flex-row flex-wrap items-center gap-2 px-3 py-2 border-b border-border">
          <Button testID="stream-chunk" size="sm" variant="outline" onPress={streamMore}>
            Stream
          </Button>
          <Button testID="append-turn" size="sm" variant="outline" onPress={appendTurn}>
            Append
          </Button>
          <Button testID="toggle-question" size="sm" variant="outline" onPress={toggleQuestion}>
            Question
          </Button>
          <Text testID="follow-state" size="xs" tone="muted">
            {atEnd() ? "at-end" : "scrolled-up"}
          </Text>
        </View>
        <View class="flex-1 min-h-0">
          <SessionView
            items={items()}
            liveIds={[items()[items().length - 1]?.id ?? ""]}
            requests={requests()}
            running={running()}
            connected
            moreHistory={false}
            loadingHistory={false}
            historyLimited={false}
            onLoadEarlier={() => {}}
            onFollowChange={(end) => atEnd.set(end)}
          />
          <View testID="composer-dock">
            <AgentAppDock>
              <AgentAppColumn>
                <Composer
                  value={[]}
                  onValueChange={() => {}}
                  status={running() ? "running" : "ready"}
                >
                  <ComposerEditor placeholder="Message the agent" />
                  <ComposerToolbar />
                </Composer>
              </AgentAppColumn>
            </AgentAppDock>
          </View>
        </View>
      </View>
    </Window>
  );
});
