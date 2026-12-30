import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import {
  AgentSchema,
  ItemSchema,
  QueuedMessageSchema,
  SessionSchema,
  SessionState,
  sessionUri,
} from "@vandra/app";
import { mount, Storage, setColorScheme, View } from "nsh";
import { Window } from "nsh/desktop";
import vectors from "../../testdata/vectors/messages/envelopes.json";
import { Conversation } from "./src/Conversation.tsx";
import { NativeClient } from "./src/client/client.ts";
import { Drafts } from "./src/client/drafts.ts";
import { languagePreference } from "./src/language.ts";

const examples = vectors as unknown as { name: string; text: string }[];
function incoming(id: bigint, kind: string, title: string, agent: string, body: string) {
  const text = examples
    .find((row) => row.name === kind)!
    .text.replace(/title="[^"]*"/, `title="${title}"`)
    .replace('agent="codex"', `agent="${agent}"`)
    .replace("What is this project?", body);
  return create(QueuedMessageSchema, { id, text, messages: ["a".repeat(26)] });
}

mount(() => {
  languagePreference.set("en");
  queueMicrotask(async () => {
    setColorScheme((await Storage.getItem("scheme")) === "dark" ? "dark" : "light");
  });
  const client = new NativeClient(undefined, new Drafts());
  const uri = sessionUri(
    new Uint8Array(32),
    "0123456789abcdef0123456789abcdef",
    "eirsijjge4ucskrlfqws4lzqge",
  );
  const queueEntries = [
    incoming(
      1n,
      "ask",
      "Release review · mobile and desktop compatibility checks",
      "codex",
      "请确认新版的搜索结果。\nCheck the empty state too.",
    ),
    create(QueuedMessageSchema, {
      id: 2n,
      text: `Update <vandra-ref uri="${uri}" title="Guide" agent="codex"/>`,
    }),
    incoming(3n, "reply", "Search", "claude", "All checks passed."),
    incoming(4n, "message", "文档校对", "pi", "保留示例中的 &lt;/vandra-message>。"),
    incoming(5n, "notice", "Build", "agy", "Preview ready for review."),
  ];
  const originals = queueEntries.map((row) => row.text);
  const session = create(SessionSchema, {
    id: "sample",
    agent: "codex",
    state: SessionState.RUNNING,
  });
  Object.assign(client.snapshot, {
    networkId: "net",
    nodeId: "node",
    selected: session.id,
    connected: true,
    sessionsReady: true,
    agents: [create(AgentSchema, { id: "codex", name: "Codex" })],
    sessions: [session],
    turnsReady: true,
    ownKey: "device",
    queueEntries,
    queued: queueEntries.length,
    items: [
      create(ItemSchema, {
        id: "request",
        kind: { case: "user", value: { text: "Review the release notes." } },
      }),
      create(ItemSchema, {
        id: "answer",
        kind: {
          case: "agent",
          value: { text: "I’ll check the examples against the latest build." },
        },
      }),
    ],
  });
  client.unqueue = async (id, run) => {
    const unchanged = queueEntries.every((row, i) => row.text === originals[i]);
    await Storage.setItem("action", `${run ? "send" : "remove"}:${id}:${unchanged}`);
  };
  client.reorderQueue = async (ids) => {
    await Storage.setItem("order", ids.join(","));
  };
  client.editQueued = async (id, text) => {
    await Storage.setItem("edited", String(id === 2n && text === `${originals[1]}!`));
  };
  return (
    <Window id="sample" title="Release notes">
      <View class="flex-1 min-h-0 bg-background">
        <Conversation client={client} snapshot={client.snapshot} />
      </View>
    </Window>
  );
});
