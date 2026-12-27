import { create } from "@bufbuild/protobuf";
import { ItemSchema } from "@vandra/app";
import { Button, Text } from "agentui/native";
import { cleanup, mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { SessionView } from "../src/views/SessionView.tsx";

function page(start: number, count: number) {
  return Array.from({ length: count }, (_, i) => {
    const n = start + i;
    return [
      create(ItemSchema, {
        id: `user-${n}`,
        kind: { case: "user", value: { text: "Inspect the acme sample." } },
      }),
      create(ItemSchema, {
        id: `answer-${n}`,
        kind: { case: "agent", value: { text: "The sample is ready." } },
      }),
    ];
  }).flat();
}
const calls = Array.from({ length: 64 }, (_, i) =>
  create(ItemSchema, {
    id: `call-${i}`,
    kind: {
      case: "toolCall",
      value: { callId: `tool-${i}`, tool: "read", input: '{"path":"~/code/app/sample.ts"}' },
    },
  }),
);
const results = calls.map((_, i) =>
  create(ItemSchema, {
    id: `result-${i}`,
    kind: { case: "toolResult", value: { callId: `tool-${i}`, output: "Sample output." } },
  }),
);
mount(() => {
  const items = signal([
    ...page(0, 320),
    create(ItemSchema, {
      id: "heavy-user",
      kind: { case: "user", value: { text: "Inspect the files." } },
    }),
    ...calls,
  ]);
  const count = signal(0);
  const timings: number[] = [];
  let timer: ReturnType<typeof setInterval> | undefined;
  let offset = 0;
  cleanup(() => {
    if (timer) clearInterval(timer);
  });
  return (
    <Window
      id="heavy-history"
      title="Heavy history benchmark"
      defaultSize={{ width: 900, height: 700 }}
    >
      <View class="flex-1 bg-background">
        <Button
          onPress={() => {
            if (timer) return;
            timer = setInterval(() => {
              const at = count();
              if (at >= results.length) {
                clearInterval(timer);
                timer = undefined;
                return;
              }
              const start = performance.now();
              items.set([...items(), results[at]!]);
              timings.push(performance.now() - start);
              count.set(at + 1);
            }, 250);
          }}
        >
          Stream
        </Button>
        <Button
          onPress={() => {
            offset -= 64;
            items.set([...page(offset, 64), ...items()]);
          }}
        >
          Prepend
        </Button>
        <Text size="xs">{`METRICS ${JSON.stringify({ count: count(), timings })}`}</Text>
        <SessionView
          items={items()}
          requests={[]}
          running
          connected
          moreHistory={false}
          loadingHistory={false}
          historyLimited={false}
          onLoadEarlier={() => {}}
        />
      </View>
    </Window>
  );
});
