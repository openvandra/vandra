import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  ItemSchema,
  SessionSchema,
  SessionState,
  ShareLevel,
  ToolKind,
} from "@vandra/app";
import { Button } from "agentui/native";
import { computed, mount, signal, View } from "nsh";
import { Window } from "nsh/desktop";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { languagePreference } from "./src/language.ts";
import { GuestConversation } from "./src/views/GuestConversation.tsx";

mount(() => {
  languagePreference.set("en");
  const client = new NativeClient(
    undefined,
    new Drafts({ read: async () => null, write: async () => {} }),
  );
  const started = Date.now() - 63000;
  const user = (id: string, text: string, offset: number) =>
    create(ItemSchema, {
      id,
      atMs: BigInt(started + offset),
      kind: { case: "user", value: { text } },
    });
  const call = (id: string, title: string) =>
    create(ItemSchema, {
      id,
      kind: {
        case: "toolCall",
        value: {
          callId: id,
          tool: "shell",
          kind: ToolKind.EXECUTE,
          title,
          input: JSON.stringify({ command: title }),
        },
      },
    });
  const result = (callId: string, offset: number) =>
    create(ItemSchema, {
      id: `${callId}-result`,
      atMs: BigInt(started + offset),
      kind: { case: "toolResult", value: { callId, output: "Complete" } },
    });
  const script = `ls -la app && grep -rn example ${"src/test/ ".repeat(30)}`;
  const pattern = "configuration|environment|".repeat(14);
  const items = [
    user("previous", "Check the build.", -20000),
    call("build", script),
    result("build", -15000),
    user("question", "Find matching settings.", 0),
    call("list", "make check"),
    result("list", 2000),
    call("search", `rg '${pattern}' src`),
  ];
  const done = signal(false);
  const guest = signal(false);
  const snapshot = computed(() => ({
    ...client.snapshot,
    connected: true,
    sessionsReady: true,
    agents: [create(AgentSchema, { id: "agent", name: "Example" })],
    selected: "sample",
    sessions: [
      create(SessionSchema, {
        id: "sample",
        agent: "agent",
        state: done() ? SessionState.IDLE : SessionState.RUNNING,
      }),
    ],
    items: done() ? [...items, result("search", 68000)] : items,
  }));
  return (
    <Window id="command-probe" title="Command rows">
      <View class="flex-1 bg-background">
        <Button testID="finish" onPress={() => done.set(true)}>
          Finish
        </Button>
        <Button testID="guest" onPress={() => guest.set(true)}>
          Guest
        </Button>
        <If when={guest()} else={<Conversation client={client} snapshot={snapshot()} />}>
          <GuestConversation
            title="Shared project"
            sharer="Owner"
            level={ShareLevel.MESSAGE}
            expiresMs={0n}
            state="connected"
            session={{
              items: [call("script", "make clean\nmake build")],
              requests: [],
              running: true,
              runningSince: started,
              connected: true,
              moreHistory: false,
              loadingHistory: false,
              historyLimited: false,
              onLoadEarlier: () => {},
            }}
            composer={<View testID="guest-box" class="h-10" />}
          />
        </If>
      </View>
    </Window>
  );
});
