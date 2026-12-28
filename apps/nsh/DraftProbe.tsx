import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  AgentState,
  ProviderKind,
  ProviderSchema,
  type Session,
  SessionSchema,
} from "@vandra/app";
import { Button } from "agentui/native";
import { mount, Storage, signal, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { NativeApp } from "./src/NativeApp.tsx";
import { ProjectComposer } from "./src/ProjectComposer.tsx";

mount(() => {
  const client = new NativeClient();
  Object.assign(client.snapshot, {
    phase: "paired",
    connected: true,
    nodeId: "synthetic-node",
    sessionsReady: true,
    agents: [
      create(AgentSchema, {
        id: "fake",
        name: "Synthetic agent",
        ownOff: true,
        providerDialects: ["openai.responses"],
      }),
    ],
  });
  client.snapshot.sessions = [
    create(SessionSchema, { id: "first", title: "Synthetic first", cwd: "/synthetic/project" }),
    create(SessionSchema, { id: "second", title: "Synthetic second", cwd: "/synthetic/project" }),
  ];
  client.snapshot.providers = [
    create(ProviderSchema, {
      id: "synthetic-provider",
      name: "Synthetic provider",
      dialects: ["openai.responses"],
      models: { "openai.responses": { ids: ["synthetic-model"] } },
    }),
  ];
  let creations = 0;
  const made = new Map<string, Session>();
  let release: (() => void) | undefined;
  client.creation.create = async (project, agent, settings) => {
    if ((await Storage.getItem("reject-once")) === "yes") {
      await Storage.setItem("reject-once", "done");
      throw new Error("Synthetic creation failure");
    }
    await Storage.setItem("creations", String(++creations));
    if ((await Storage.getItem("defer")) === "yes") {
      await new Promise<void>((resolve) => {
        release = resolve;
        void Storage.setItem("defer", "waiting");
      });
    }
    await Storage.setItem("created-provider", settings?.provider ?? "");
    await Storage.setItem("created-project", JSON.stringify(project));
    const id = project ? `session-${project.split("/").at(-1)}` : "synthetic-session";
    made.set(
      id,
      create(SessionSchema, {
        id,
        title: "New conversation",
        cwd: project,
        agent,
        provider: settings?.provider,
        model: settings?.model,
      }),
    );
    return id;
  };
  client.latestSession = async (id) => {
    const session = made.get(id);
    if (session && (await Storage.getItem("changed-provider")) === "yes")
      return { ...session, provider: "another-provider" };
    return session;
  };
  client.sendTo = async (id, text, files = [], _steer = false, originNode?: string) => {
    if (originNode !== client.snapshot.nodeId)
      throw new Error(`Unexpected originNode: ${originNode} !== ${client.snapshot.nodeId}`);
    await Storage.setItem("sent-origin", `${originNode}/${id}`);
    if (id === "second") {
      if (id !== client.snapshot.selected)
        throw new Error(`Unexpected originSession: ${id} !== ${client.snapshot.selected}`);
      if ((await Storage.getItem("refuse-once")) === "yes") {
        await Storage.setItem("refuse-once", "done");
        throw new Error("The Node is disconnected.");
      }
      await Storage.setItem("second-files", JSON.stringify(files.map((file) => file.size)));
      await Storage.setItem("second-message", text);
      return;
    }
    if ((await Storage.getItem("upload-failure")) === "yes") {
      await Storage.setItem("upload-failure", id);
      throw new Error("Synthetic upload failure before enqueue");
    }
    await Storage.setItem("sent-session", id);
    await Storage.setItem("sent-files", JSON.stringify(files.map((file) => file.size)));
    await Storage.setItem("sent-message", text);
  };
  const listeners = new Set<Parameters<NativeClient["watch"]>[0]>();
  const publish = () => {
    for (const listener of listeners) listener(client.snapshot);
  };
  client.watch = (listener) => {
    listeners.add(listener);
    listener(client.snapshot);
    return () => {
      listeners.delete(listener);
    };
  };
  client.open = (id) => {
    if (release && id === "second" && client.snapshot.selected === id) {
      release();
      release = undefined;
    } else if (!id || client.snapshot.sessions.some((session) => session.id === id)) {
      client.snapshot = { ...client.snapshot, selected: id };
      publish();
    }
    void Storage.setItem("opened-session", id);
  };
  const checkout = signal("/synthetic/project/a");
  const checkoutMode = signal<boolean | undefined>(undefined);
  let account: string | null = null;
  let prepared = 0;
  void Storage.getItem("checkout-mode").then(async (mode) => {
    account = (await Storage.getItem("draft-account")) ?? null;
    if (account) {
      client.snapshot.agents[0]!.agentAccounts = true;
      client.snapshot.sessions[0]!.agent = "fake";
      client.snapshot.sessions[0]!.provider = "previous";
      if (account !== "missing")
        client.snapshot.providers.push(
          create(ProviderSchema, {
            id: "previous",
            name: "Previous account",
            agent: "fake",
            kind: ProviderKind.AGENT_ACCOUNT,
            state: account === "signedOut" ? AgentState.SIGNED_OUT : AgentState.READY,
            accountModels: [{ id: "previous-model" }],
          }),
        );
    }
    checkoutMode.set(mode === "yes");
  });
  const prepare = async () => {
    if (account) {
      await Storage.setItem("prepared", String(++prepared));
      if (account === "during") {
        // The client has a fresher snapshot than the mounted composer.
        client.snapshot = {
          ...client.snapshot,
          providers: client.snapshot.providers.filter((p) => p.id !== "previous"),
        };
      }
    }
    return checkout();
  };
  return (
    <>
      <If when={checkoutMode() === false}>
        <NativeApp client={client} />
      </If>
      <If when={checkoutMode()}>
        <View class="flex-1">
          <Button testID="checkout-b" onPress={() => checkout.set("/synthetic/project/b")}>
            Select checkout B
          </Button>
          <ProjectComposer
            client={client}
            state={client.snapshot}
            project="/synthetic/project"
            targetKey={checkout()}
            prepare={prepare}
            disabled={false}
            onSession={client.open}
          />
        </View>
      </If>
    </>
  );
});
