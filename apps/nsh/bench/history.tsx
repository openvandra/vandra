import { create } from "@bufbuild/protobuf";
import { ItemSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, signal, View } from "nsh";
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
        id: `call-${n}`,
        kind: {
          case: "toolCall",
          value: { callId: `tool-${n}`, tool: "read", input: '{"path":"~/code/app/sample.ts"}' },
        },
      }),
      create(ItemSchema, {
        id: `result-${n}`,
        kind: { case: "toolResult", value: { callId: `tool-${n}`, output: "Sample output." } },
      }),
      create(ItemSchema, {
        id: `answer-${n}`,
        kind: { case: "agent", value: { text: "The sample is ready." } },
      }),
    ];
  }).flat();
}
mount(() => {
  const items = signal(page(0, 320));
  let offset = 0;
  return (
    <Window id="history" title="History benchmark" defaultSize={{ width: 900, height: 700 }}>
      <View class="flex-1 bg-background">
        <Button
          onPress={() => {
            offset -= 64;
            items.set([...page(offset, 64), ...items()]);
          }}
        >
          Prepend
        </Button>
        <SessionView
          items={items()}
          requests={[]}
          running={false}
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
