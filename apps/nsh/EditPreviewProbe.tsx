import { mount, Scroll, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { languagePreference } from "./src/language.ts";
import { Compaction } from "./src/views/Compaction.tsx";
import { ReceivedMessage } from "./src/views/ReceivedMessage.tsx";

mount(() => {
  languagePreference.set("en");
  const mode = signal("");
  queueMicrotask(async () => {
    setColorScheme((await Storage.getItem("scheme")) === "light" ? "light" : "dark");
    mode.set((await Storage.getItem("mode")) ?? "letter");
  });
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
        </View>
      </Scroll>
    </Window>
  );
});
