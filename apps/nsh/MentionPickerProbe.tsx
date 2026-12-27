import { create, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { AgentSchema, SessionSchema } from "@vandra/app";
import { AgentAppPage, type ComposerPart, type ComposerRef } from "agentui/native";
import { mount, Storage, signal } from "nsh";
import { Window } from "nsh/desktop";
import { NativeClient } from "./src/client/client.ts";
import { toldMirror } from "./src/client/told-mirror.ts";
import { composerMessage, composerSuggestions } from "./src/composer-suggestions.ts";
import { StartMention } from "./src/StartMention.tsx";
import { NewConversationComposer } from "./src/views/NewConversationComposer.tsx";

mount(() => {
  const client = new NativeClient();
  const state = {
    ...client.snapshot,
    connected: true,
    networkId: "01".repeat(32),
    nodeResourceId: "02".repeat(16),
    nodeName: "Synthetic first Node",
    selected: "current",
    agents: [
      create(AgentSchema, {
        id: "fake",
        name: "Synthetic agent",
        models: [{ id: "synthetic-model", name: "Synthetic model" }],
      }),
    ],
    sessions: [create(SessionSchema, { id: "current", cwd: "/synthetic/project", agent: "fake" })],
  };
  client.findFiles = async () => ({
    $typeName: "vandra.app.v1.FoundFiles",
    files: [],
    partial: false,
  });
  const remote = {
    mirror: toldMirror([
      {
        id: "other-session",
        data: toBinary(
          SessionSchema,
          create(SessionSchema, {
            id: "other-session",
            title: "Other Node conversation",
            agent: "fake",
          }),
        ),
      },
    ]).open,
  } as Remote;
  client.mentions.attach(async () => [
    { id: "03".repeat(16), name: "Synthetic other Node", remote },
  ]);
  const value = signal<ComposerPart[]>([]);
  let actions: ComposerRef | undefined;
  const open = signal(false);
  const suggestions = composerSuggestions(
    client,
    () => state,
    () => open.set(true),
  );
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="mentions"
      title="Synthetic mentions"
      defaultSize={{ width: 960, height: 760 }}
    >
      <AgentAppPage title="Conversation mentions">
        <StartMention
          state={state}
          open={open()}
          onOpenChange={open.set}
          onPick={(mention) => actions?.insert([{ mention }, { text: " " }])}
        />
        <NewConversationComposer
          actions={(next) => {
            actions = next;
          }}
          value={value()}
          onValueChange={value.set}
          status="ready"
          suggestions={suggestions.items()}
          suggestionStatus={suggestions.status()}
          onSuggestionQueryChange={suggestions.query}
          onSubmit={(next) => {
            void Storage.setItem("sent", composerMessage(next));
            value.set([]);
          }}
        />
      </AgentAppPage>
    </Window>
  );
});
