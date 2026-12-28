import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type Item, ItemSchema, PlanStatus, ToolKind } from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { SessionView } from "./src/views/SessionView.tsx";

type Kind = MessageInitShape<typeof ItemSchema>["kind"];
const item = (id: string, kind: Kind) => create(ItemSchema, { id, kind });
const answer = (text: string) => item("answer", { case: "agent", value: { text } });
const call = (kind: ToolKind, tool = "tool") =>
  item("call", {
    case: "toolCall",
    value: { callId: "call", kind, tool, title: "Synthetic call", input: '{"n":1}' },
  });
const result = (output: string, blob?: string) =>
  item("result", {
    case: "toolResult",
    value: { callId: "call", output, images: blob ? [{ blob, width: 32, height: 32 }] : [] },
  });
const plan = (text: string) =>
  item("plan", {
    case: "plan",
    value: { whole: true, steps: [{ id: "step", text, status: PlanStatus.IN_PROGRESS }] },
  });
const shown = (...names: string[]) =>
  JSON.stringify({
    shown: names.map((name) => ({ blob: `image/${name}`, name, type: "text/plain", size: 1 })),
  });

// What each kind of item is as it changes in place, under one id.
const stages: Record<string, Item[][]> = {
  answer: [
    [answer("Synthet")],
    [answer("Synthetic reply, st")],
    [answer("Synthetic reply, streamed whole.")],
  ],
  notice: [
    [item("notice", { case: "notice", value: { text: "Synthetic notice" } })],
    [item("notice", { case: "notice", value: { text: "Synthetic notice, updated" } })],
  ],
  compaction: [
    [item("compact", { case: "compaction", value: { summary: "" } })],
    [item("compact", { case: "compaction", value: { summary: "Synthetic summary." } })],
  ],
  plan: [[plan("First step")], [plan("First step, reworded")]],
  tool: [[call(ToolKind.READ)], [call(ToolKind.READ), result("Synthetic output.", "image/read")]],
  picture: [[call(ToolKind.READ), result("", "image/only")]],
  images: [
    [call(ToolKind.EXECUTE), result("", "image/first")],
    [call(ToolKind.EXECUTE), result("", "image/second")],
  ],
  files: [
    [call(ToolKind.UNSPECIFIED, "show_files"), result(shown("first.txt"))],
    [call(ToolKind.UNSPECIFIED, "show_files"), result(shown("first.txt", "second.txt"))],
  ],
  orphan: [[result("Partial out")], [result("Partial output, whole.")]],
};

mount(() => {
  const name = signal("answer");
  const stage = signal(0);
  const mode = signal<"from" | "range">("from");
  return (
    <Window id="streaming-probe" title="Streaming probe">
      <View class="flex-1 bg-background">
        <View class="flex-row flex-wrap">
          <Each of={Object.keys(stages)}>
            {(key) => (
              <Button
                testID={`show-${key()}`}
                onPress={() => {
                  stage.set(0);
                  name.set(key());
                }}
              >
                {key()}
              </Button>
            )}
          </Each>
          <Button testID="next" onPress={() => stage.set(stage() + 1)}>
            Next
          </Button>
          <Button
            testID="selection-mode"
            onPress={() => mode.set(mode() === "from" ? "range" : "from")}
          >
            Selection mode
          </Button>
        </View>
        <SessionView
          items={stages[name()]![stage()]!}
          liveIds={["answer"]}
          requests={[]}
          selection={{ mode: mode(), selected: [], full: false, onToggle: () => {} }}
          onLoadMedia={(blob) => {
            void Storage.setItem("requested-blob", blob);
          }}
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
