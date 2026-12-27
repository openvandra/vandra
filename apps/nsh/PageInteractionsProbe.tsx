import "./src/runtime/message-channel.ts";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  AgentSchema,
  LanSchema,
  ProjectSchema,
  SearchResultsSchema,
  SearchSchema,
  SessionSchema,
} from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { toldMirror } from "./src/client/told-mirror.ts";
import { answering } from "./src/fixture-remote.ts";
import { MessageSearch } from "./src/MessageSearch.tsx";
import { NetworkSettings } from "./src/NetworkSettings.tsx";
import { NewDraft } from "./src/NewDraft.tsx";
import { ProjectDetails } from "./src/ProjectDetails.tsx";

mount(() => {
  const client = new NativeClient();
  const page = signal("project");
  const text = signal("");
  const connected = signal(true);
  const path = "/repo";
  const topology = ["Fast", "Slow", "Away"].map((name) => ({
    id: name,
    name,
    os: "linux",
    connection: name === "Away" ? ("disconnected" as const) : ("connected" as const),
  }));
  Object.assign(client.snapshot, {
    phase: "paired",
    networkId: "local",
    nodeId: "Fast",
    nodeName: "Fast",
    connected: true,
    sessionsReady: true,
    topology,
    projects: [create(ProjectSchema, { path })],
    agents: [
      create(AgentSchema, { id: "fake", name: "Test", models: [{ id: "model", name: "Test" }] }),
    ],
    sessions: [
      create(SessionSchema, {
        id: "first",
        title: "Read notes",
        native: "notes",
        agent: "fake",
        cwd: path,
      }),
      create(SessionSchema, {
        id: "second",
        title: "Earlier reply",
        native: "prior",
        agent: "fake",
        cwd: path,
      }),
    ],
    sidebarNodes: topology.slice(1).map((m) => ({
      key: m.id,
      name: m.name,
      resource: m.id,
      projects: [],
      requests: [],
      sessions: Array.from({ length: 1850 }, (_, i) =>
        create(SessionSchema, { id: String(i), title: `Other ${i}`, agent: "fake" }),
      ),
    })),
  });
  const remote = (fast: boolean) =>
    ({
      mirror: (...args: Parameters<Remote["mirror"]>) =>
        Object.assign(toldMirror().open(...args), { get: () => undefined }),
      ...answering(async (name, data) => {
        if (name === "worktree.list" || !fast) return new Promise<Uint8Array>(() => {});
        const query = fromBinary(SearchSchema, data).text;
        await Storage.setItem("asked", query);
        if (query === "old") await new Promise((resolve) => setTimeout(resolve, 850));
        return toBinary(
          SearchResultsSchema,
          create(SearchResultsSchema, {
            hits: [
              {
                agent: "fake",
                native: query === "old" ? "prior" : "notes",
                match: query,
                matches: 1,
              },
            ],
          }),
        );
      }),
    }) as unknown as Remote;
  let reset = false;
  let replace = () => {};
  client.networkSettings.attach(
    {
      mirror: (_name: string, notify: () => void) => {
        const mirror = {
          synced: !reset,
          close: () => {},
          rows: () =>
            mirror.synced
              ? [
                  {
                    data: toBinary(
                      LanSchema,
                      create(LanSchema, {
                        enabled: true,
                        urls: [reset ? "https://new.example.invalid" : "https://example.invalid"],
                      }),
                    ),
                  },
                ]
              : [],
        };
        replace = () => {
          mirror.synced = true;
          notify();
        };
        queueMicrotask(() => {
          notify();
          reset = true;
        });
        return mirror;
      },
    } as unknown as Remote,
    "Fast",
  );
  const sessions = signal(client.snapshot.sessions);
  const many = () =>
    sessions.set(
      Array.from({ length: 3700 }, (_, i) =>
        create(SessionSchema, {
          id: `s${i}`,
          title: `Session notes ${i}`,
          agent: "fake",
          cwd: path,
        }),
      ),
    );
  const here = remote(true);
  client.projectSettings.attach(here, "Fast");
  client.worktrees.attach(here, "Fast");
  client.machineSearch.sync(["Fast", "Slow", "Away"], (key) =>
    key === "Fast" ? here : remote(false),
  );
  const open = (id: string) => void Storage.setItem("opened", id);
  return (
    <View class="flex-1">
      <View class="flex-row">
        <Button onPress={() => page.set("draft")}>Draft</Button>
        <Button onPress={() => connected.set(false)}>Disconnect</Button>
        <Button onPress={() => page.set("search")}>Find</Button>
        <If when={page() === "settings"}>
          <Button onPress={() => connected.set(true)}>Reconnect</Button>
          <Button onPress={() => replace()}>Replace</Button>
        </If>
        <If when={page() === "project"}>
          <Button onPress={() => page.set("settings")}>Settings</Button>
          <Button onPress={many}>Many</Button>
        </If>
      </View>
      <If when={page() === "settings"}>
        <NetworkSettings
          client={client}
          state={{ ...client.snapshot, connected: connected() }}
          page="lan"
        />
      </If>
      <If when={page() === "project"}>
        <ProjectDetails
          client={client}
          state={{ ...client.snapshot, connected: connected(), sessions: sessions() }}
          path={path}
          onSession={open}
          onStart={() => page.set("draft")}
          onDefaults={() => {}}
        />
      </If>
      <If when={page() === "draft"}>
        <NewDraft
          client={client}
          state={{ ...client.snapshot, connected: connected() }}
          project={path}
          onProject={() => {}}
          projects={[]}
          onProjects={() => {}}
          toNode={async () => {}}
          onSession={open}
        />
      </If>
      <If when={page() === "search"}>
        <MessageSearch
          client={client}
          state={client.snapshot}
          text={text()}
          onText={text.set}
          onOpen={(_, target) => {
            if ("session" in target) open(target.session);
          }}
        />
      </If>
    </View>
  );
});
