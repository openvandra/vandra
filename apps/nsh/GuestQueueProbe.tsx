import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { State } from "@openvandra/keywire/state";
import { SendMessageSchema, SharedSchema, SharedSessionSchema, ShareLevel } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Picker, Storage, View } from "nsh";
import { Window } from "nsh/desktop";
import { shareId } from "../web/src/sessions/guestModel.ts";
import { createBlackholeRemote } from "./src/client/blackhole-remote.ts";
import { NativeGuest } from "./src/client/guest.ts";
import { Guest } from "./src/Guest.tsx";

mount(() => {
  const shared = create(SharedSchema, {
    id: new Uint8Array([1]),
    reach: {},
    grant: { session: "session", level: ShareLevel.MESSAGE },
  });
  const view = create(SharedSessionSchema, {
    title: "Shared build",
    level: ShareLevel.MESSAGE,
    queued: [{ id: 1n, text: "A", attachments: [{ name: "a.txt", blob: "share/a" }] }],
  });
  const bh = createBlackholeRemote({
    collections: {
      [`share/${shareId(shared.id)}`]: [
        { id: "session", data: toBinary(SharedSessionSchema, view) },
      ],
    },
    allow: ["session.send"],
    answer: async (_, data) => {
      const { text, attachments } = fromBinary(SendMessageSchema, data);
      const files = attachments.map(({ name, blob }) => [name, blob]);
      await Storage.setItem("sent", JSON.stringify({ text, files }));
      return new Uint8Array();
    },
  });
  bh.remote.writeBlob = async () => "share/b";
  const original = State.open;
  State.open = (async () =>
    ({ guest: () => bh.remote, close: async () => {} }) as never) as typeof State.open;
  const guest = new NativeGuest(shared, { keypair: { publicKey: new Uint8Array(32) } as never });
  State.open = original;
  cleanup(
    guest.watch(() => {
      void Storage.setItem("queue", guest.state.get("queue")?.phase ?? "idle");
    }),
  );
  const pick = Picker.pickFiles;
  let finishPick: () => void;
  Picker.pickFiles = async () => {
    await new Promise<void>((resolve) => {
      finishPick = resolve;
      void Storage.setItem("picking", "true");
    });
    const file = new File(["B"], "b.txt", { type: "text/plain" });
    return [{ file, name: file.name, size: file.size, type: file.type, status: "read" as const }];
  };
  cleanup(() => {
    guest.close();
    Picker.pickFiles = pick;
  });
  return (
    <Window id="guest-queue" title="Guest queue">
      <View class="flex-1">
        <Button testID="finish-pick" onPress={() => finishPick()}>
          Finish file selection
        </Button>
        <Button
          testID="accept"
          onPress={() => {
            const command = bh.calls.find((call) => call.name === "queue.remove")!;
            command.resolve({ accepted: true, result: new Uint8Array() });
          }}
        >
          Accept removal
        </Button>
        <Button
          testID="record"
          onPress={() => {
            const command = bh.calls.find((call) => call.name === "queue.remove")!;
            bh.setOutcome(command.id!, {
              state: "accepted",
              epoch: new Uint8Array([1]),
              digest: new Uint8Array([2]),
            });
          }}
        >
          Record outcome
        </Button>
        <Guest guest={guest} onBack={() => {}} />
      </View>
    </Window>
  );
});
