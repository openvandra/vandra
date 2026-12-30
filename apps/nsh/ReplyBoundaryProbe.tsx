import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { formatRef, SessionSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Scroll, Storage, signal, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { replySession } from "./src/client/native-links.ts";
import { AnswerMarkdown, ReplyLinks } from "./src/views/AnswerMarkdown.tsx";
import { LiveBody } from "./src/views/LiveBody.tsx";

const a =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
const b = a.slice(0, -26) + "gbsukzmfuxc6mbrgiztinjwg4a";
const ref = (title: string) => formatRef("ref", { uri: a, title });
const first = ref("First");
const broken = `<vandra-ref uri="${a}" title="[Switch](${b})`;
const manual = "<pre>\n[Manual](https://example.org/original)\n</pre>\n";
const table = "| Name | Detail |\n| --- | --- |\n";
const examples = [
  ...[
    "See [doc](https://example.com/long…",
    "Note [^1",
    "See ![pic",
    "Fix [bug",
    "Use `foo",
    "Try **bold",
  ].map((t) => "Ready: " + ref(t) + " done"),
  `<pre>\n${first}\n</pre>\n<script>\n${first}\n</script>\n<!--\n\n${first}\n-->\n<div>\nline1\n- item\n**bold**\n</div>`,
  manual + first,
  manual + "<vandra-example/>",
  `${first}\n# ${broken}`,
  table + `| ${first} | ${broken}`,
  `${first}\n# ${broken}` + " `code` &amp; [Other](" + b + ")\n",
  `${first}\n<vandra-ref uri="${a}" -x="1" title="[Open](${b})"/>`,
  first + " see " + b,
  first + " see " + b + "#open=bad",
  ref("a".repeat(100)).repeat(40) + '[keep]: /manual "' + "x".repeat(7000) + '"',
  '![`<vandra-ref uri="vandra://app" title="Example"/>`](cid:missing)',
  `<${a}> [${a}](${a}) [   ](${a}) <vandra-ref uri="${a}"/> ${ref("Written")}`,
  `> Line 1\n> Line 2 &amp; \\* ${broken}\n${b} end`,
  "[`" + first + "`](" + b + ") [Open](" + a + ' "<vandra-ref")',
  table + `| ${first} | present |\n| other | partial`,
  `${first}\n# ${broken}" duplicate="x" duplicate="y"/>`,
  table +
    `| ${first} | present |\n` +
    Array.from({ length: 220 }, (_, i) => `| row-${i} | value |\n`).join("") +
    `| last | ${ref("Last")} |\n`,
  ref(a),
  "- " + first + "\n" + Array.from({ length: 220 }, (_, i) => "- step-" + i + "\n").join(""),
];

mount(() => {
  const client = new NativeClient();
  cleanup(() => void client.close());
  let visits = 0;
  const item = signal(-1);
  const live = signal(true);
  const generation = signal(0);
  const title = signal("Local name");
  const target = replySession(a)!;
  const state = {
    ...client.snapshot,
    networkId: target.network,
    nodeResourceId: target.node,
    nodeId: "local",
    get sessions() {
      return [create(SessionSchema, { id: target.session, title: title() })];
    },
  };
  return (
    <View class="flex-1 gap-2">
      <View class="flex-row flex-wrap">
        <Each of={examples.map((_, i) => i)} key={(i) => i}>
          {(i) => (
            <Button
              testID={`sample-${i()}`}
              onPress={() => {
                live.set(true);
                item.set(i());
              }}
            >
              {String(i())}
            </Button>
          )}
        </Each>
      </View>
      <View class="flex-row">
        <Button testID="end" onPress={() => live.set(false)}>
          Finish
        </Button>
        <Button testID="reopen" onPress={() => generation.set(generation() + 1)}>
          Reload
        </Button>
        <Button testID="rename" onPress={() => title.set("New name")}>
          Rename
        </Button>
      </View>
      <ReplyLinks.Provider
        value={{
          state,
          network: () => undefined,
          open: (link) => void Storage.setItem("visit", ++visits + "/" + link.session),
        }}
      >
        <Each of={[generation()]} key={(g) => g}>
          {() => (
            <If when={item() >= 0}>
              <If
                when={item() === 24}
                else={<LiveBody answer fallback={examples[item()]!} live={live()} />}
              >
                <Scroll class="flex-1" testID="list-body">
                  <AnswerMarkdown compact text={examples[item()]!} streaming={live()} />
                </Scroll>
              </If>
            </If>
          )}
        </Each>
      </ReplyLinks.Provider>
    </View>
  );
});
