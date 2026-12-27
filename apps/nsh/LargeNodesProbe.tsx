import "./src/runtime/message-channel.ts";
import { KeptDevice } from "@openvandra/keywire/nodekit";
import { State } from "@openvandra/keywire/state";
import { cleanup, keymap, mount, Storage } from "nsh";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { profileValues, resetProfile } from "./src/client/profile.ts";
import { NativeApp } from "./src/NativeApp.tsx";
import { SyntheticNetwork } from "./src/synthetic-network.ts";

// Five machines with as much as people have after a year of work, their agents
// at it all the while, below the real client and the real app.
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
  // How long the app could not answer, and how much of the time it worked: what
  // a beat is late by.
  let last = performance.now();
  let since = last;
  let busy = 0;
  let longest = 0;
  let late: number[] = [];
  let lastFrame = last;
  let maxFrameGapMs = 0;
  let lateFrames: number[] = [];
  let alive = true;
  const frameStep = () => {
    if (!alive) return;
    const now = performance.now();
    const gap = now - lastFrame;
    lastFrame = now;
    if (gap > maxFrameGapMs) maxFrameGapMs = gap;
    if (gap > 100 && lateFrames.length < 12) lateFrames.push(Math.round(gap));
    requestAnimationFrame(frameStep);
  };
  requestAnimationFrame(frameStep);
  cleanup(() => {
    alive = false;
  });
  const spans: Record<string, number> = {};
  let going:
    | {
        from: number;
        wallStart: number;
        busyStart: number;
        decodesStart: number;
        node: string;
      }
    | undefined;
  const offline = { nodes: 0, error: "" };

  const totalBaseDecodes = () => {
    const net = client.network;
    if (!net) return 0;
    let sum = 0;
    for (const n of net.nodes.values()) {
      sum += n.sessions.decodeCount + n.projects.decodeCount + n.requests.decodeCount;
    }
    return sum;
  };

  const checkSwitched = () => {
    const { snapshot } = client;
    if (!going) return;
    offline.nodes = Math.max(
      offline.nodes,
      snapshot.topology.filter((machine) => machine.connection === "disconnected").length,
    );
    offline.error ||= snapshot.error;
    const there =
      snapshot.nodeId === going.node &&
      snapshot.connected &&
      snapshot.sessionsReady &&
      snapshot.sessions.length === network.node(going.node).size.sessions &&
      snapshot.projects.length === network.node(going.node).size.projects;
    if (!there) return;
    const active = going;
    going = undefined;
    requestAnimationFrame(() => {
      const doneAt = performance.now();
      spans.switch = Math.round(doneAt - active.from);
      spans.switchWallStart = active.wallStart;
      spans.switchWallEnd = Date.now();
      spans.switchBusyMs = Math.round(busy - active.busyStart);
      spans.switchDecodes = totalBaseDecodes() - active.decodesStart;
      void Storage.setItem("switched", client.snapshot.nodeId);
    });
  };

  const tick = () => {
    const at = performance.now();
    const gap = at - last - 5;
    last = at;
    if (gap > 2) busy += gap;
    if (gap > 100) late.push(Math.round(gap));
    longest = Math.max(longest, gap);
    checkSwitched();
  };
  // Late or not, the beat is work of its own: without it the app has only its own.
  let beat: ReturnType<typeof setInterval> | undefined = setInterval(tick, 5);
  cleanup(() => clearInterval(beat));
  const select = client.selectNode.bind(client);
  client.selectNode = (node) => {
    going = {
      from: performance.now(),
      wallStart: Date.now(),
      busyStart: busy,
      decodesStart: totalBaseDecodes(),
      node,
    };
    const result = select(node);
    void result.then(
      () => checkSwitched(),
      () => {},
    );
    return result;
  };
  const open = client.open.bind(client);
  client.open = (id) => {
    const from = performance.now();
    open(id);
    if (!id) return;
    requestAnimationFrame(() =>
      requestAnimationFrame(() => {
        spans.open = Math.round(performance.now() - from);
        void Storage.setItem("opened", id);
      }),
    );
  };
  let stop: (() => void) | undefined;
  keymap.bind(
    {
      "mod+shift+1": () => {
        since = last = lastFrame = performance.now();
        busy = longest = maxFrameGapMs = 0;
        late = [];
        lateFrames = [];
        for (const name of Object.keys(spans)) delete spans[name];
        offline.nodes = 0;
        offline.error = "";
        void Storage.setItem("switched", "");
        void Storage.setItem("opened", "");
      },
      "mod+shift+2": () => {
        const at = performance.now();
        void Storage.setItem(
          "clock",
          JSON.stringify({
            at,
            wall: Date.now(),
            busy: Math.round((busy / (at - since)) * 100),
            busyMs: Math.round(busy),
            longest: Math.round(longest),
            late: late.slice(0, 12),
            maxFrameGapMs: Math.round(maxFrameGapMs),
            lateFrames,
            connected: network.connected,
            offline,
            ...spans,
          }),
        );
      },
      "mod+shift+3": () => {
        stop ??= network.work(() => client.snapshot.selected);
      },
      "mod+shift+4": () => {
        stop?.();
        stop = undefined;
      },
      "mod+shift+5": () => {
        clearInterval(beat);
        beat = beat ? undefined : setInterval(tick, 5);
      },
      "mod+shift+6": () => {
        network.batchRows = network.batchRows === 40 ? 1024 : 40;
      },
      "mod+shift+7": () => {
        resetProfile();
      },
      "mod+shift+8": () => {
        void Storage.setItem("profile", JSON.stringify(profileValues()));
      },
    },
    { when: "always", overFocused: true },
  );
  cleanup(() => {
    stop?.();
    void client.close();
  });
  const from = performance.now();
  const ready = client.watch((snapshot) => {
    checkSwitched();
    if (snapshot.sessions.length !== 3700 || spans.start) return;
    spans.start = Math.round(performance.now() - from);
    void Storage.setItem("started", "true");
  });
  cleanup(ready);
  void client.restore();
  return (
    <Window id="main" title="Vandra NSH" defaultSize={{ width: 1100, height: 760 }}>
      <NativeApp client={client} />
    </Window>
  );
});
