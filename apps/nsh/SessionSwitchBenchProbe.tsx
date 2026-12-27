import "./src/runtime/message-channel.ts";
import { KeptDevice } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { cleanup, keymap, mount, Storage } from "nsh";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";
import { SyntheticNetwork } from "./src/synthetic-network.ts";

// Same 5-machine 7,000-session dataset as LargeNodesProbe.tsx.
const network = new SyntheticNetwork([
  { sessions: 3700, projects: 300, running: 6 },
  { sessions: 1500, projects: 80, running: 3 },
  { sessions: 600, projects: 40, running: 1 },
  { sessions: 600, projects: 40, running: 1 },
  { sessions: 600, projects: 40, running: 0 },
]);
network.install(State, KeptDevice);

mount(() => {
  const client = new NativeClient();
  const node0Key = network.nodes[0]!.key;
  const node1Key = network.nodes[1]!.key;
  const m0A = "0abcdefghijklmnopqrs000000";
  const m0B = "0abcdefghijklmnopqrs000001";
  const m1A = "1abcdefghijklmnopqrs000000";

  let waiting:
    | {
        kind: string;
        targetNode: string;
        targetSession: string;
        minItems: number;
        start: number;
      }
    | undefined;

  const checkDone = () => {
    if (!waiting) return;
    const snap = client.snapshot;
    const matchNode = snap.nodeId === waiting.targetNode;
    const matchSession = snap.selected === waiting.targetSession;
    const matchItems =
      waiting.minItems === 0
        ? snap.sessions.length === network.node(waiting.targetNode).size.sessions
        : snap.items.length >= waiting.minItems;
    if (!matchNode || !matchSession || !matchItems) return;
    const current = waiting;
    waiting = undefined;
    const syncMs = performance.now() - current.start;
    requestAnimationFrame(() =>
      requestAnimationFrame(() => {
        const renderMs = performance.now() - current.start;
        void Storage.setItem(
          "bench-result",
          JSON.stringify({
            kind: current.kind,
            syncMs: Number(syncMs.toFixed(2)),
            renderMs: Number(renderMs.toFixed(2)),
            items: client.snapshot.items.length,
            selected: client.snapshot.selected,
            nodeId: client.snapshot.nodeId,
            at: performance.now(),
          }),
        );
      }),
    );
  };

  const startMeasure = (
    kind: string,
    targetNode: string,
    targetSession: string,
    minItems: number,
  ) => {
    waiting = { kind, targetNode, targetSession, minItems, start: performance.now() };
  };

  keymap.bind(
    {
      "mod+shift+1": () => {
        startMeasure("same-A", node0Key, m0A, 100);
        client.open(m0A);
        checkDone();
      },
      "mod+shift+2": () => {
        startMeasure("same-B", node0Key, m0B, 100);
        client.open(m0B);
        checkDone();
      },
      "mod+shift+3": () => {
        startMeasure("cross-M1", node1Key, m1A, 100);
        void (client.selectNode as (key: string, sessionId?: string) => Promise<void>)(
          node1Key,
          m1A,
        ).then(() => {
          if (client.snapshot.selected !== m1A) client.open(m1A);
          checkDone();
        });
      },
      "mod+shift+4": () => {
        startMeasure("cross-M0", node0Key, m0A, 100);
        void (client.selectNode as (key: string, sessionId?: string) => Promise<void>)(
          node0Key,
          m0A,
        ).then(() => {
          if (client.snapshot.selected !== m0A) client.open(m0A);
          checkDone();
        });
      },
      "mod+shift+5": () => {
        startMeasure("machine-M1", node1Key, "", 0);
        void client.selectNode(node1Key).then(() => checkDone());
      },
      "mod+shift+6": () => {
        startMeasure("machine-M0", node0Key, "", 0);
        void client.selectNode(node0Key).then(() => checkDone());
      },
    },
    { when: "always", overFocused: true },
  );

  const stop = client.watch((snap) => {
    checkDone();
    const net = client.network;
    if (
      net &&
      snap.connected &&
      snap.sessionsReady &&
      net.node(node0Key)?.sessions.size === 3700 &&
      net.node(node1Key)?.sessions.size === 1500
    ) {
      void Storage.setItem("bench-ready", "yes");
    }
  });

  cleanup(() => {
    stop();
    void client.close();
  });

  void client.restore();

  return (
    <Window id="main" title="Switch Bench" defaultSize={{ width: 1100, height: 760 }}>
      <NativeApp client={client} />
    </Window>
  );
});
