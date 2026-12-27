import "./src/runtime/message-channel.ts";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { type Mirror, Remote } from "@openvandra/keywire/state";
import { cleanup, keymap, mount, Storage } from "nsh";
import fixture from "./.nsh/node.json";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";

// What the client has open of the Node's requests, its own list included.
let open = 0;
const mirror = Remote.prototype.mirror;
Remote.prototype.mirror = function (this: Remote, collection, ...rest) {
  const made = mirror.call(this, collection, ...rest);
  if (collection === "requests") {
    open++;
    const close = made.close.bind(made);
    let closed = false;
    made.close = () => {
      if (!closed) open--;
      closed = true;
      close();
    };
  }
  return made as Mirror;
};

// Asks the real client whether a request is still asked, in each case there is.
mount(() => {
  const client = new NativeClient(memoryDeviceStore());
  cleanup(() => void client.close());
  cleanup(
    client.watch((state) => {
      void Storage.setItem(
        "client",
        JSON.stringify({
          phase: state.phase,
          connected: state.connected,
          agents: state.agents.length,
          asked: state.requests.filter((request) => !request.answer).length,
          requests: state.requests.length,
        }),
      );
    }),
  );
  const ask = async (name: string, id: string) => {
    const before = open;
    let calls = 0;
    const stop = client.stillAsked(id, () => calls++);
    await new Promise((resolve) => setTimeout(resolve, 1500));
    await Storage.setItem(name, JSON.stringify({ calls, left: open - before }));
    stop();
  };
  const actions = {
    "mod+shift+1": () => ask("away", "none"),
    "mod+shift+2": async () => {
      await client.create(fixture.project);
      await client.sendTo(client.snapshot.selected, "ask synthetic");
    },
    "mod+shift+3": () => ask("waiting", client.snapshot.requests[0]!.id),
    "mod+shift+4": async () => {
      const [request] = client.snapshot.requests;
      if (request?.kind.case !== "permission") throw new Error("Expected a permission request");
      await client.answer(request.id, request.kind.value.options[0]!.id);
      await ask("answered", request.id);
    },
  };
  keymap.bind(
    Object.fromEntries(
      Object.entries(actions).map(([key, act]) => [
        key,
        () => void (async () => act())().catch((cause) => Storage.setItem("failed", String(cause))),
      ]),
    ),
    { when: "always", overFocused: true },
  );
  return <NativeApp client={client} initialInvite={fixture.invite} />;
});
