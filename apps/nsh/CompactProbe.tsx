import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { Uncertain } from "@openvandra/keywire/state";
import {
  AgentSchema,
  ItemSchema,
  ProjectSchema,
  SessionSchema,
  SessionState,
  SessionUsageSchema,
} from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { NativeClient, type Snapshot } from "./src/client/client.ts";
import { languagePreference } from "./src/language.ts";
import { NativeApp } from "./src/NativeApp.tsx";

mount(() => {
  const ready = signal(false);
  const holding = signal(false);
  const switching = signal(false);
  const client = new NativeClient();
  const listeners = new Set<(snap: Snapshot) => void>();
  const notify = () => {
    const next = { ...client.snapshot };
    for (const fn of listeners) fn(next);
  };
  client.watch = (fn) => {
    listeners.add(fn);
    fn({ ...client.snapshot });
    return () => {
      listeners.delete(fn);
    };
  };
  client.open = (id) => {
    client.snapshot.selected = id;
    void Storage.setItem("opened-session", id);
    notify();
  };
  client.findFiles = async () => ({ files: [] }) as never;

  const calls: { id: string; node?: string }[] = [];
  const recordCalls = () => void Storage.setItem("compact-calls", JSON.stringify(calls));
  let releasePending: (() => void) | undefined;

  void (async () => {
    languagePreference.set("en");
    const allowCompact = (await Storage.getItem("compact")) !== "no";
    const nativeId = (await Storage.getItem("native")) ?? "s1";
    const elsewhere = (await Storage.getItem("elsewhere")) === "yes";
    const sessionState =
      (await Storage.getItem("state")) === "running" ? SessionState.RUNNING : SessionState.IDLE;
    const connected = (await Storage.getItem("connected")) !== "no";
    const modelName = (await Storage.getItem("model-name")) ?? "Sample Model";
    const busy = (await Storage.getItem("busy")) === "yes";
    const result = (await Storage.getItem("result")) ?? "ok";
    holding.set(result === "hold" || result === "hold-reject");
    switching.set((await Storage.getItem("switching")) === "yes");

    Object.assign(client.snapshot, {
      phase: "paired",
      connected,
      sessionsReady: true,
      selected: "s1",
      routers: [],
      nodeId: "node-1",
      nodeName: "Development",
      nodeOS: "macos",
      route: { kind: "direct" },
      rtt: 12,
      topology: [{ id: "node-1", name: "Development", os: "macos", connection: "connected" }],
      projects: [create(ProjectSchema, { path: "/synthetic/project" })],
      agents: [
        create(AgentSchema, {
          id: "fake",
          name: "Synthetic agent",
          compact: allowCompact,
          fork: result === "uncertain",
          models: [{ id: "sample-model", name: modelName }],
          permissions: [{ id: "safe", label: "Ask before changes" }],
        }),
      ],
      sessions: [
        create(SessionSchema, {
          id: "s1",
          native: nativeId,
          model: "sample-model",
          permission: "safe",
          title: "First conversation",
          agent: "fake",
          state: sessionState,
          elsewhere: elsewhere ? { terminal: true } : undefined,
          createdMs: BigInt(Date.now()),
          cwd: "/synthetic/project",
        }),
        create(SessionSchema, {
          id: "s2",
          native: "s2",
          model: "sample-model",
          permission: "safe",
          title: "Second conversation",
          agent: "fake",
          state: SessionState.IDLE,
          createdMs: BigInt(Date.now() - 60_000),
          cwd: "/synthetic/project",
        }),
      ],
      usage: [
        create(SessionUsageSchema, {
          agent: "fake",
          native: nativeId,
          context: 110800n,
          window: 258400n,
          models: [{ cost: 1.25 }],
        }),
        create(SessionUsageSchema, {
          agent: "fake",
          native: "s2",
          context: 42000n,
          window: 200000n,
          models: [{ cost: 0.4 }],
        }),
      ],
      sessionCommands: busy
        ? new Map([["s1", { operation: "compact" as const, phase: "pending" as const }]])
        : new Map(),
    });

    const unknown = async (): Promise<never> => {
      await Storage.setItem("unknown", "yes");
      throw new Uncertain(new Uint8Array(16), "The Node did not answer in time.");
    };
    if (result === "uncertain") {
      client.snapshot.items = [
        create(ItemSchema, { id: "reply", kind: { case: "agent", value: { text: "Reply" } } }),
      ];
      client.snapshot.itemOffsets = new Map([["reply", 0n]]);
      client.fork = unknown;
      client.addProject = unknown;
      client.projectSettings.remove = unknown;
      client.archiveSession = unknown;
      client.renameSession = unknown;
    }
    if (result === "hold" || result === "hold-reject") {
      client.archiveSession = async () => {
        void Storage.setItem("archive-started", "yes");
        await new Promise<void>((resolve) => {
          releasePending = resolve;
        });
        if (result === "hold-reject") throw new Error("First archive declined");
      };
    }
    client.recoverSession = async () => {
      if (result === "uncertain") return unknown();
      void Storage.setItem("recovery-started", "yes");
      await new Promise<void>((resolve) => {
        releasePending = resolve;
      });
      if (result === "hold-reject") throw new Error("First recovery declined");
    };
    Object.assign(client, {
      compact: async (id = client.snapshot.selected, originNode?: string) => {
        calls.push({ id, node: originNode });
        recordCalls();
        if (result === "uncertain") return unknown();
        if (result === "reject") throw new Error("Cannot compact now");
        if (result === "hold" || result === "hold-reject") {
          await new Promise<void>((resolve) => {
            releasePending = resolve;
          });
          try {
            if (result === "hold-reject") throw new Error("Cannot compact now");
          } finally {
            void Storage.setItem("compact-settled", "yes");
          }
        }
      },
    });

    recordCalls();
    notify();
    ready.set(true);
    await Storage.setItem("ready", "yes");
  })();

  return (
    <View class="flex-1 min-h-0">
      <If when={ready() && switching()}>
        <Button
          testID="switch-node"
          onPress={() => {
            client.snapshot.nodeId = "node-2";
            client.snapshot.nodeName = "Second machine";
            notify();
          }}
        >
          Switch Node
        </Button>
      </If>
      <If when={ready() && holding()}>
        <View class="shrink-0">
          <Button testID="release-compact" size="sm" onPress={() => releasePending?.()}>
            Release
          </Button>
        </View>
      </If>
      <View class="flex-1 min-h-0">
        <If when={ready()}>
          <NativeApp client={client} />
        </If>
      </View>
    </View>
  );
});
