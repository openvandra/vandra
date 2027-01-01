import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { formatInvite, formatRef, ItemSchema, OptionKind, RequestSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Storage, signal, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { captureText, type LiveText } from "./src/client/live-text.ts";
import { AnswerMarkdown, ReplyLinks } from "./src/views/AnswerMarkdown.tsx";
import { LiveBody } from "./src/views/LiveBody.tsx";
import { PermissionView } from "./src/views/PermissionView.tsx";

const sessionA =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
const sessionB =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/gbsukzmfuxc6mbrgiztinjwg4a";
const agentRef =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/agents/claude";
const invite = formatInvite({
  network: "a".repeat(52),
  id: "a".repeat(26),
  key: `${"b".repeat(51)}a`,
  secret: "a".repeat(52),
  at: "https://node.example.test",
  open: "fausukzmfuxc6mbrgiztinjwg4",
});
const twin = `https://node.example.test/#/${invite.slice("vandra://".length)}`;

const completedBody = [
  `Done: <vandra-ref uri="${sessionA}" title="Plan &quot;alpha&quot; &amp; &lt;beta&gt; &#124; ok" agent="agy-acp" project="acme" node="desk"/>`,
  `请看<vandra-ref uri="${sessionA}" title="会话甲" agent="claude"/><vandra-ref uri="${sessionB}" title="会话乙" agent="codex"/>，继续。`,
  `- <vandra-ref uri="${sessionA}" title="ListRef" agent="claude"/>`,
  `| Item | Ref |\n| --- | --- |\n| one | <vandra-ref uri="${sessionB}" title="Table a&#124;b" agent="codex"/> |`,
  `See note[^1].\n\n[^1]: <vandra-ref uri="${sessionA}" title="NoteRef" agent="claude"/>`,
  `Inline: \`<vandra-ref uri="${sessionA}" title="InInlineCode"/>\``,
  `\`\`\`html\n<vandra-ref uri="${sessionA}" title="InFenceCode"/>\n\`\`\``,
  `Broken: <vandra-ref uri="${sessionA}" title="UnclosedBroken`,
].join("\n\n");

function images(place: string) {
  const title = formatRef("ref", { uri: sessionA, title: "HiddenImageTitle" });
  return [
    `![${place} remote text](https://example.test/pixel.png '${title}')`,
    `![${place} data text](data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg== '${title}')`,
  ].join("\n\n");
}

const securityBody = [
  images("Reply"),
  `<vandra-ref uri="${sessionA}" title="[Injected](https://evil.test) **bold**" agent="claude"/>`,
  formatRef("ref", { uri: invite, title: "InviteTag" }),
  `<vandra-ref uri="${twin}" title="TwinTag"/>`,
  `<vandra-ref uri="${sessionA}#open=bad" title="FragTag"/>`,
  '<vandra-ref uri="vandra://app" title="AppTag"/>',
  '<vandra-ref uri="javascript:alert(1)" title="JsTag"/>',
  "[SpoofTag](vandra-ref:deadbeef/0)",
  `<vandra-ref uri="${agentRef}" title="AgentTag" agent="claude"/>`,
].join("\n\n");

const ref = (uri: string, title = "Same") => formatRef("ref", { uri, title });
const notes = "See [^1] and [^2].\n\n";
const partial = `<vandra-ref uri="${sessionA}" title="Half`;
const edits = [
  ref(sessionA),
  ref(sessionB),
  ref(invite),
  ref(agentRef),
  ref(sessionA, "Changed"),
  `[${ref(sessionA, "Inner")}](${sessionB}) ${ref(invite, "Inert")}`,
  `[Task#1](${sessionA}) [Task](${sessionA}) [Task](${sessionA}) ${ref(sessionA)}${ref(sessionA)}`,
  `${notes}[^2]: ${ref(sessionA)}\n\n`,
  `${notes}[^2]: ${ref(sessionA)}\n\n[^1]: ${ref(sessionB)}\n`,
  `See ${sessionA} and [^1].\n\n[^1]: ${partial}`,
  "| Col |\n| --- |\n| See [^1] |\n\n[^1]: <vandra-r",
  `[Note]: ${partial}`,
  `[Note]: ${partial}`,
  `![${ref(sessionA, "AltWords")}](cid:missing) See[^1]\n\n[^1]: Text`,
  `${"`"}<vandra-ref uri="cut${"`"}\n${"`"}${ref(sessionA, "Example")}${"`"}`,
];

const streamChunks = [
  "Ready: ",
  "<",
  "vandra-r",
  `ef uri="${sessionA.slice(0, 40)}`,
  `${sessionA.slice(40)}" title="StreamedChip" agent="agy-acp"/`,
  `> done.\n\n| Col |\n| --- |\n| <vandra-ref uri="${sessionB}" title="TableUnclosed`,
];

const permissionRequest = create(RequestSchema, {
  kind: {
    case: "permission",
    value: {
      tool: "Synthetic tool",
      detail: `[PermSession](${sessionA}) [PermWeb](https://example.test) ${ref(sessionA, "PermTag")}\n\n${images("Permission")}`,
      options: [{ id: "allow", label: "Allow", kind: OptionKind.ALLOW_ONCE }],
    },
  },
});

mount(() => {
  const client = new NativeClient();
  cleanup(() => void client.close());
  const mode = signal<"completed" | "streaming" | "security">("completed");
  const edit = signal(-1);
  const live = signal(true);
  const step = signal(0);
  const dirty = new Set<LiveText>();
  const streamItem = create(ItemSchema, {
    id: "stream-answer",
    kind: { case: "agent", value: { text: streamChunks[0]! } },
  });
  const append = captureText(streamItem, dirty)!;
  const agentSource = streamItem.kind.case === "agent" ? streamItem.kind.value : undefined;
  let visits = 0;

  const pushNext = () => {
    const next = step() + 1;
    if (next < streamChunks.length) {
      step.set(next);
      append(streamChunks[next]!);
      for (const buffer of dirty) buffer.notify();
      dirty.clear();
    } else {
      live.set(false);
    }
  };

  return (
    <View class="flex-1 gap-2 p-2">
      <View class="flex-row gap-2">
        <Button testID="mode-completed" onPress={() => mode.set("completed")}>
          Completed
        </Button>
        <Button testID="mode-streaming" onPress={() => mode.set("streaming")}>
          Streaming
        </Button>
        <Button testID="mode-security" onPress={() => mode.set("security")}>
          Security
        </Button>
        <Button testID="stream-next" onPress={pushNext}>
          Next
        </Button>
      </View>
      <View class="flex-row">
        <Each of={edits.map((_, i) => i)} key={(i) => i}>
          {(i) => (
            <Button testID={`edit-${i()}`} onPress={() => edit.set(i())}>
              {String(i())}
            </Button>
          )}
        </Each>
      </View>
      <ReplyLinks.Provider
        value={{
          state: client.snapshot,
          network: () => undefined,
          open: (target) => void Storage.setItem("reply-visit", `${++visits}/${target.session}`),
        }}
      >
        <If when={edit() >= 0}>
          <LiveBody fallback={edits[edit()]!} answer live={edit() >= 7 && edit() <= 11} />
        </If>
        <If when={edit() < 0 && mode() === "completed"}>
          <LiveBody fallback={completedBody} answer live={false} />
        </If>
        <If when={mode() === "streaming"}>
          <LiveBody source={agentSource} fallback="" answer live={live()} />
        </If>
        <If when={mode() === "security"}>
          <View class="gap-3">
            <AnswerMarkdown text={securityBody} streaming={false} />
            <PermissionView
              request={permissionRequest}
              connected
              pending={false}
              accepted={false}
              uncertain={false}
              error=""
              onAnswer={() => {}}
            />
          </View>
        </If>
      </ReplyLinks.Provider>
    </View>
  );
});
