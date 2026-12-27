import type { ComposerPart } from "agentui/native";
import { Button } from "agentui/native";
import { mount, Storage, signal, Text, View } from "nsh";
import { Drafts } from "./src/client/drafts.ts";
import { ComposerFiles } from "./src/composer-files.ts";
import { draftBox } from "./src/draft-box.ts";

// A message box alone, each thing that happens to it a button: what a dictation
// writes in it comes without the composer, which takes no typing while it sends.
mount(() => {
  let load = () => {};
  const loading = new Promise<void>((resolve) => {
    load = resolve;
  });
  const editing = signal(false);
  const box = draftBox({
    drafts: new Drafts({
      read: async () => {
        await loading;
        return Storage.getItem("drafts");
      },
      write: (value) => Storage.setItem("drafts", value),
    }),
    files: new ComposerFiles(),
    network: () => "one",
    key: () => "laptop/first",
    paused: editing,
  });
  const words = (value: ComposerPart[]) => value.map((part) => part.text ?? "").join("");
  let delivered = () => {};
  const steps: Record<string, () => void> = {
    load,
    write: () => box.value.set([{ text: "Sent" }]),
    dictated: () => box.value.set([{ text: `${words(box.value())} and dictated` }]),
    send: () => {
      delivered = box.sending();
    },
    deliver: () => delivered(),
    edit: () => {
      editing.set(true);
      box.value.set([]);
    },
    cancel: () => {
      box.restore();
      editing.set(false);
    },
  };
  return (
    <View class="flex-1 bg-background p-4">
      <Each of={Object.keys(steps)} key={(name) => name}>
        {(name) => (
          <Button testID={name()} onPress={() => steps[name()]?.()}>
            {name()}
          </Button>
        )}
      </Each>
      <Text>{`Box: ${words(box.value())}.`}</Text>
    </View>
  );
});
