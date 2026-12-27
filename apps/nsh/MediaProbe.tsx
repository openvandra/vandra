import { create } from "@bufbuild/protobuf";
import { ItemSchema, ToolKind } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { SessionView } from "./src/views/SessionView.tsx";

const call = create(ItemSchema, {
  id: "call",
  kind: {
    case: "toolCall",
    value: { callId: "call", kind: ToolKind.READ, title: "Read screenshot" },
  },
});
const result = create(ItemSchema, {
  id: "result",
  kind: {
    case: "toolResult",
    value: {
      callId: "call",
      output: "Sample",
      images: [{ blob: "image/example", width: 32, height: 32 }],
    },
  },
});
mount(() => {
  const items = signal([call, result]);
  let n = 0;
  const load = (blob: string) => {
    void Storage.setItem("requested-blob", blob);
  };
  return (
    <Window id="media-probe" title="Media probe">
      <View class="flex-1 bg-background">
        <Button
          onPress={() =>
            items.set([
              create(ItemSchema, {
                id: "call",
                kind: {
                  case: "toolCall",
                  value: { callId: "call", kind: ToolKind.EXECUTE, title: "Take screenshot" },
                },
              }),
              result,
            ])
          }
        >
          Use screenshot
        </Button>
        <Button
          onPress={() => {
            n++;
            items.set([
              ...items(),
              create(ItemSchema, {
                id: `notice-${n}`,
                kind: { case: "notice", value: { text: "Updated" } },
              }),
            ]);
          }}
        >
          Update turn
        </Button>
        <SessionView
          items={items()}
          requests={[]}
          onLoadMedia={load}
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
