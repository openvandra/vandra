import type { ComposerPart, ComposerSuggestion } from "agentui/native";
import { Button } from "agentui/native";
import { cleanup, colorScheme, mount, Storage, setColorScheme, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { mentionFileList, mentionSuggestions } from "./src/views/mentionSuggestions.ts";
import { NewConversationComposer } from "./src/views/NewConversationComposer.tsx";

mount(() => {
  const value = signal<ComposerPart[]>([]);
  const files = signal<ComposerSuggestion[]>([]);
  const query = signal<string | null>(null);
  const path = signal<string[]>([]);
  let timer: ReturnType<typeof setTimeout> | undefined;
  cleanup(() => {
    if (timer !== undefined) clearTimeout(timer);
  });
  const search = () => {
    if (timer !== undefined) clearTimeout(timer);
    files.set([]);
    if (query() === null || (!query() && path().at(-1) !== mentionFileList)) return;
    timer = setTimeout(() => {
      files.set([{ trigger: "@", id: "/example/app.ts", label: "app.ts" }]);
      void Storage.setItem("fixture-files-ready", "true");
    }, 500);
  };
  return (
    <Window id="mentions" title="Mentions fixture">
      <View class="flex-1 justify-end bg-background p-4">
        <Button
          testID="appearance"
          onPress={() => setColorScheme(colorScheme() === "dark" ? "light" : "dark")}
        >
          Appearance
        </Button>
        <NewConversationComposer
          value={value()}
          onValueChange={value.set}
          status="ready"
          onSubmit={(next) => {
            void Storage.setItem("fixture-mention", JSON.stringify(next));
          }}
          suggestions={mentionSuggestions({
            start: () => {
              void Storage.setItem("fixture-start", "true");
            },
            commands: [],
            query: query(),
            path: path(),
            conversations: [
              {
                trigger: "@",
                id: "example-session",
                label: "Example conversation",
              },
            ],
            files: files(),
          })}
          onSuggestionQueryChange={(next) => {
            void Storage.setItem("fixture-query", next ?? "closed");
            query.set(next);
            search();
          }}
          onSuggestionPathChange={(next) => {
            void Storage.setItem("fixture-path", JSON.stringify(next));
            path.set(next);
            search();
          }}
        />
      </View>
    </Window>
  );
});
