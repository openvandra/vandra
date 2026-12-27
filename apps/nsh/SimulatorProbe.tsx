import "./src/runtime/message-channel.ts";
import { cleanup, effect, lifecycle, mount, Storage } from "nsh";
import { Window } from "nsh/desktop";
import { LanDiscovery, QrScanner } from "vandra-mobile";
import fixture from "./.nsh/simulator.json";
import { NativeClient } from "./src/client/client.ts";
import { identityDeviceStore } from "./src/client/identity-store.ts";
import { parseNearby } from "./src/client/nearby.ts";
import { interruptFixtureConnections } from "./src/fixture-network.ts";
import { fileIdentityStore } from "./src/identity.ts";
import { NetworkShell } from "./src/NetworkShell.tsx";
import { shareFile } from "./src/share-file.ts";
import { shownFiles } from "./src/views/shownFiles.ts";

const config = fixture as unknown as {
  nodes: { invite: string; project: string; relay: string }[];
  control: string;
};
let active: NativeClient | undefined;
let account = "";
let result: unknown;
let resumes = 0;
let transitions: string[] = [];
class ProbeClient extends NativeClient {
  constructor(name: string) {
    super(identityDeviceStore(fileIdentityStore(name)));
    active = this;
    account = name;
  }
  override async resume() {
    resumes++;
    return super.resume();
  }
}
async function command(op: { action: string; value?: string }) {
  const client = active;
  if (!client) throw new Error("Probe is not ready");
  switch (op.action) {
    case "scan":
      return QrScanner.scan();
    case "cancel-scan":
      return QrScanner.cancel();
    case "discover": {
      const nodes = parseNearby(await LanDiscovery.scan());
      if (nodes.length !== 1)
        throw new Error(`Expected one synthetic advertisement, got ${nodes.length}`);
      return client.pairNearby(nodes[0]);
    }
    case "pair": {
      const invite = op.value?.startsWith("http")
        ? op.value
        : config.nodes[Number(op.value)]?.invite;
      if (
        !invite ||
        !config.nodes.some(
          (node: { invite: string }) => new URL(node.invite).origin === new URL(invite).origin,
        )
      )
        throw new Error("Pairing must target a configured synthetic Node");
      return client.pair(invite);
    }
    case "open":
      return client.open(op.value ?? client.snapshot.sessions[0]?.id ?? "");
    case "check":
      return client.checkMessage(op.value ?? client.snapshot.unsent[0]?.id ?? "");
    case "create":
      return client.create(config.nodes[Number(op.value)].project);
    case "send":
      return client.send(op.value ?? "");
    case "stop":
      return client.stop();
    case "outage":
      return interruptFixtureConnections();
    case "forget":
      return client.forget();
    case "share": {
      const file = client.snapshot.items
        .flatMap((item) =>
          item.kind.case === "toolResult"
            ? (() => {
                const shown = shownFiles("show_files", item.kind.value.output);
                return [...shown.files, ...shown.media];
              })()
            : [],
        )
        .find((file) => file.name === op.value);
      if (!file) throw new Error("No recorded synthetic file");
      return shareFile(await client.downloadFile(file.blob));
    }
    default:
      throw new Error("Unknown probe action");
  }
}
async function poll() {
  const snapshot = active?.snapshot;
  const response = await fetch(config.control, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      account,
      resumes,
      transitions,
      result,
      phase: snapshot?.phase,
      connected: snapshot?.connected,
      selected: snapshot?.selected,
      network: snapshot?.networkId,
      node: snapshot?.nodeId,
      nodeResourceId: snapshot?.nodeResourceId,
      error: snapshot?.error,
      sessions: snapshot?.sessions
        .slice(0, 8)
        .map((s) => ({ id: s.id, state: s.state, title: s.title })),
      items: snapshot?.items.slice(-12).map((i) => ({
        id: i.id,
        kind: i.kind.case,
        text:
          i.kind.case === "agent" || i.kind.case === "user" ? i.kind.value.text.slice(0, 2048) : "",
      })),
      unsent: snapshot?.unsent,
      catalog: await Storage.getItem("native-networks"),
    }),
  });
  const op = (await response.json()) as { action?: string; value?: string };
  if (op.action) {
    result = { action: op.action, phase: "started" };
    // Keep reporting while the OS share sheet is open.
    void command({ action: op.action, value: op.value })
      .then(() => {
        result = { action: op.action, phase: "done" };
      })
      .catch((error) => {
        result = { action: op.action, phase: "failed", error: String(error) };
      });
  }
}
mount(() => {
  effect(() => {
    transitions = [...transitions.slice(-15), lifecycle()];
  });
  let polling = false;
  const timer = setInterval(() => {
    if (polling) return;
    polling = true;
    void poll()
      .catch(() => {})
      .finally(() => {
        polling = false;
      });
  }, 500);
  cleanup(() => clearInterval(timer));
  return (
    <Window titleBar={{ style: "hidden" }} id="main" title="Vandra NSH">
      <NetworkShell createClient={(name) => new ProbeClient(name)} />
    </Window>
  );
});
