import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { RequestSchema } from "@vandra/app";
import { cleanup, keymap, mount, Storage, signal, View } from "nsh";
import fixture from "./.nsh/node.json";
import { NativeClient } from "./src/client/client.ts";
import { muteFixtureSockets } from "./src/fixture-network.ts";
import { PermissionRequest } from "./src/PermissionRequest.tsx";

const memory = memoryDeviceStore();
let held = Promise.resolve();
const store = { ...memory, load: () => held.then(memory.load) };

// The app comes back while a secret is on its way, which the Node never gets.
// The connection, the loss of the command and its outcome are real; this Node
// asks for no secrets, so the card is shown for a permission it waits for.
class ProbeClient extends NativeClient {
  sent = 0;
  override async answerSecret(id: string) {
    const request = this.snapshot.requests.find((candidate) => candidate.id === id);
    if (request?.kind.case !== "permission") throw new Error("Expected a permission request");
    const option = request.kind.value.options[0]!.id;
    await Storage.setItem("sent", String(++this.sent));
    if (this.sent % 2 === 0) return this.answer(id, option);
    muteFixtureSockets(true);
    setTimeout(() => {
      held = new Promise((resolve) => setTimeout(resolve, 1500));
      void this.resume();
      muteFixtureSockets(false);
    }, 300);
    return this.answer(id, option);
  }
}

const stillAsked = NativeClient.prototype.stillAsked;
NativeClient.prototype.stillAsked = function (this: NativeClient, id, fn) {
  try {
    return stillAsked.call(this, id, fn);
  } catch (cause) {
    void Storage.setItem("failed", String(cause));
    throw cause;
  }
};

mount(() => {
  const client = new ProbeClient(store);
  cleanup(() => void client.close());
  const connected = signal(false);
  // Whether the page never sees the connection go, as when it is back within
  // the same frame.
  const unseen = signal(false);
  const asked = signal("");
  cleanup(
    client.watch((state) => {
      connected.set(state.connected);
      const open = state.requests.find((request) => !request.answer);
      if (open) asked.set(open.id);
      void Storage.setItem(
        "client",
        JSON.stringify({
          connected: state.connected,
          agents: state.agents.length,
          waiting: state.requests.filter((request) => !request.answer).length,
        }),
      );
    }),
  );
  const ask = async () => {
    await client.create(fixture.project);
    await client.sendTo(client.snapshot.selected, "ask synthetic");
  };
  const actions = {
    "mod+shift+1": () => client.pair(fixture.invite),
    "mod+shift+2": ask,
    "mod+shift+3": async () => {
      unseen.set(true);
      await ask();
    },
  };
  keymap.bind(
    Object.fromEntries(
      Object.entries(actions).map(([key, act]) => [
        key,
        () => void act().catch((cause) => Storage.setItem("failed", String(cause))),
      ]),
    ),
    { when: "always", overFocused: true },
  );
  return (
    <View class="flex-1">
      <Each of={asked() ? [asked()] : []} key={(id) => id}>
        {(id) => (
          <PermissionRequest
            client={client}
            request={create(RequestSchema, {
              id: id(),
              kind: {
                case: "secret",
                value: { label: "Synthetic token", fields: [{ name: "token", label: "Token" }] },
              },
            })}
            connected={unseen() || connected()}
            snapshot={client.snapshot}
          />
        )}
      </Each>
    </View>
  );
});
