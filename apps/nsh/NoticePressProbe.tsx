import "./src/runtime/message-channel.ts";
import { memoryDeviceStore } from "@openvandra/keywire/nodekit";
import { cleanup, keymap, mount, Storage, signal } from "nsh";
import { Window } from "nsh/desktop";
import fixture from "./.nsh/node.json";
import { NativeClient } from "./src/client/client.ts";
import { noticeId } from "./src/client/notices.ts";
import { NativeApp } from "./src/NativeApp.tsx";
import { pressNotice } from "./src/notifications.ts";

const memory = memoryDeviceStore();
// Coming back waits for the saved pairing: held, there is time to do more.
let held = Promise.resolve();
const store = { ...memory, load: () => held.then(memory.load) };
const elsewhere = "on-the-second-node";

// Presses a notification at the moments a real one may be pressed at. Each run
// is the app started anew, with the pairing that was saved.
function Run(props: { index: number; onClient: (client: NativeClient) => void }) {
  const client = new NativeClient(store);
  props.onClient(client);
  // Clean-ups run last first: closing publishes, which must not be written over
  // what the next run says.
  cleanup(() => void client.close());
  cleanup(
    client.watch((state) => {
      void Storage.setItem(
        "client",
        JSON.stringify({
          run: props.index,
          phase: state.phase,
          connected: state.connected,
          settled: client.settled,
          node: state.nodeId,
          nodes: state.sidebarNodes.map((node) => node.key),
          selected: state.selected,
          sessions: state.sessions.map((session) => session.id),
          elsewhere: state.sidebarNodes.map((node) => node.sessions.map((session) => session.id)),
        }),
      );
    }),
  );
  return <NativeApp client={client} initialInvite={fixture.invite} persistent />;
}

mount(() => {
  const run = signal(0);
  let client: NativeClient;
  let network = "";
  let here = "";
  let second = "";
  const conversations: string[] = [];
  const press = (node: string, session: string, of = network) =>
    pressNotice(noticeId({ network: of, node, session }));
  const actions = {
    // Two conversations, the second one open.
    "mod+shift+1": async () => {
      for (let i = 0; i < 2; i++) {
        await client.create(fixture.project);
        conversations.push(client.snapshot.selected);
      }
      await client.renameSession(conversations[0]!, "Synthetic first conversation");
      network = client.snapshot.networkId;
      here = client.snapshot.nodeId;
      second = client.snapshot.sidebarNodes[0]!.key;
      await Storage.setItem("conversations", JSON.stringify(conversations));
    },
    "mod+shift+2": async () => {
      void client.resume();
      press(here, conversations[0]!);
    },
    "mod+shift+3": async () => {
      void client.resume();
      press(second, elsewhere);
    },
    "mod+shift+4": async () => {
      run.set(run() + 1);
    },
    "mod+shift+5": async () => press(here, conversations[0]!),
    "mod+shift+6": async () => {
      void client.restore();
    },
    "mod+shift+7": async () => {
      void client.restore();
      press(second, elsewhere);
    },
    "mod+shift+8": async () => {
      void client.resume();
      press(here, conversations[0]!, "another-network");
    },
    "mod+shift+0": async () => {
      held = new Promise((resolve) => setTimeout(resolve, 1000));
      void client.resume();
      press(second, elsewhere);
    },
    // The next way to a Node takes a second.
    "mod+shift+h": async () => {
      held = new Promise((resolve) => setTimeout(resolve, 1000));
    },
    // The next way to a Node fails, a second later.
    "mod+shift+j": async () => {
      await Storage.removeItem("refused");
      held = new Promise((_resolve, reject) => {
        setTimeout(() => {
          held = Promise.resolve();
          void Storage.setItem("refused", "true");
          reject(new Error("Synthetic lost pairing"));
        }, 1000);
      });
      held.catch(() => {});
    },
    // The app comes back, which takes a second.
    "mod+shift+i": async () => {
      held = new Promise((resolve) => setTimeout(resolve, 1000));
      void client.resume();
    },
    // Pressed while the client closes, before the next one is there.
    "mod+shift+9": async () => {
      press(here, conversations[0]!);
      let late = -1;
      client.watch(() => late++);
      await client.close();
      await Storage.setItem("late", String(late));
      run.set(run() + 1);
    },
  };
  keymap.bind(
    Object.fromEntries(
      Object.entries(actions).map(([key, act]) => [
        key,
        () => void act().catch((cause) => Storage.setItem("failed", String(cause))),
      ]),
    ),
    { when: "always" },
  );
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="main"
      title="Vandra NSH"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <Each of={[run()]} key={(index) => index}>
        {(index) => (
          <Run
            index={index()}
            onClient={(next) => {
              client = next;
            }}
          />
        )}
      </Each>
    </Window>
  );
});
