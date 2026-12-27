import type { DictationChannel } from "@vandra/app";
import type { ComposerPart } from "agentui/native";
import { Button } from "agentui/native";
import { lifecycle, mount, Storage, signal, Text, View } from "nsh";
import { Window } from "nsh/desktop";
import type { NativeClient } from "./src/client/client.ts";
import { dictation } from "./src/dictation.ts";
import { NewConversationComposer } from "./src/views/NewConversationComposer.tsx";

const events: string[] = [];
const log = (event: string) => {
  events.push(event);
  void Storage.setItem("events", JSON.stringify(events));
};
// The microphone's permission, asked and answered by the test.
let allow: ((id: number) => void) | undefined;
let frames = 0;
let takes = 0;
const capture = {
  start: () => {
    log("asked");
    return new Promise<number>((resolve) => {
      allow = resolve;
    });
  },
  next: async () => (frames-- > 0 ? "AAA=" : null),
  stop: async (id: number) => log(`stopped ${id}`),
  finish: async () => {},
};
const client = {
  dictate: async (): Promise<DictationChannel> => {
    let end!: () => void;
    const ended = new Promise<void>((resolve) => {
      end = resolve;
    });
    return {
      send: async () => log("sent"),
      end: async () => end(),
      abandon: () => {
        log("abandoned");
        end();
      },
      next: async () => {
        await ended;
        return null;
      },
    };
  },
} as unknown as NativeClient;

function Page() {
  const value = signal<ComposerPart[]>([]);
  const voice = dictation(client, capture);
  return (
    <NewConversationComposer
      value={value()}
      onValueChange={value.set}
      status="ready"
      onSubmit={() => {}}
      voiceInput={voice}
    />
  );
}

mount(() => {
  const shown = signal(true);
  return (
    <Window id="dictation-probe" title="Dictation probe">
      <View class="flex-1 justify-end bg-background p-4">
        <Text>{`App ${lifecycle()}`}</Text>
        <Button testID="close-page" onPress={() => shown.set(false)}>
          Close page
        </Button>
        <Button
          testID="allow"
          onPress={() => {
            frames = 1;
            allow?.(++takes);
          }}
        >
          Allow
        </Button>
        <If when={shown()}>
          <Page />
        </If>
      </View>
    </Window>
  );
});
