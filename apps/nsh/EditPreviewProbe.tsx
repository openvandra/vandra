import { create } from "@bufbuild/protobuf";
import { FileChangeKind, FileChangeSchema } from "@vandra/app";
import { AgentTurn } from "agentui/native";
import { mount, Scroll, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { languagePreference } from "./src/language.ts";
import { Compaction } from "./src/views/Compaction.tsx";
import { editChanges, editToolParts } from "./src/views/editChanges.ts";
import { ReceivedMessage } from "./src/views/ReceivedMessage.tsx";

mount(() => {
  languagePreference.set("en");
  const mode = signal("");
  queueMicrotask(async () => {
    setColorScheme((await Storage.getItem("scheme")) === "light" ? "light" : "dark");
    mode.set((await Storage.getItem("mode")) ?? "diff");
  });
  const parts = () => {
    const data = mode();
    const count = data === "short" ? 32 : data === "diff" ? 6000 : 600;
    const kind =
      data === "add"
        ? FileChangeKind.ADD
        : data === "remove"
          ? FileChangeKind.DELETE
          : FileChangeKind.UPDATE;
    const path = "src/trails.ts";
    const lines = Array.from(
      { length: count },
      (_, i) => "const mile" + (i + 1) + " = " + (i + 1) + ";",
    );
    const diff =
      kind === FileChangeKind.UPDATE
        ? [
            "@@ -21," + count + " +21," + count + " @@ route",
            ...lines.map((line, i) => (i === 1 ? "-" : i === 2 ? "+" : " ") + line),
          ].join("\n")
        : lines.join("\n");
    return editToolParts(
      { type: "tool", status: "done", id: "review", kind: "edit" },
      editChanges("review", [create(FileChangeSchema, { path, kind, diff })]),
    );
  };
  const body =
    "## Field notes\n\nTake the **north trail**.\n\n| Stop | Distance |\n| --- | --- |\n| Grove | 3 km |\n\n- Bring water\n- Wear boots\n\n" +
    "Follow the **blue** markers.\n\n".repeat(320) +
    "## Trail end";
  return (
    <Window id="changes" title="Review">
      <Scroll class="flex-1 bg-background text-foreground" testID="document">
        <View class="p-4 gap-3">
          <If when={mode() === "letter"}>
            <ReceivedMessage
              envelope={{ from: { title: "Trail guide", uri: "sample" }, kind: "message", body }}
            />
          </If>
          <If when={mode() === "summary"}>
            <Compaction running={false} summary={body} />
          </If>
          <If when={!!mode() && !["letter", "summary"].includes(mode())}>
            <AgentTurn id="example" status="done" parts={parts()} />
          </If>
        </View>
      </Scroll>
    </Window>
  );
});
