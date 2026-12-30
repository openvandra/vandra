import "./src/runtime/message-channel.ts";
import { create } from "@bufbuild/protobuf";
import { formatRef, ItemSchema } from "@vandra/app";
import { Button } from "agentui/native";
import { cleanup, mount, Scroll, Storage, signal, View } from "nsh";
import { NativeClient } from "./src/client/client.ts";
import { captureText, type LiveText } from "./src/client/live-text.ts";
import { languagePreference } from "./src/language.ts";
import { ReplyLinks, replyDocument } from "./src/views/AnswerMarkdown.tsx";
import { Compaction } from "./src/views/Compaction.tsx";
import { LiveBody } from "./src/views/LiveBody.tsx";

const a =
  "vandra://networks/aebagbafaydqqcikbmga2dqpcaireeyuculbogazdinryhi6d4qa/nodes/fausukzmfuxc6mbrgiztinjwg4/sessions/fausukzmfuxc6mbrgiztinjwg4";
const b = a.slice(0, -26) + "gbsukzmfuxc6mbrgiztinjwg4a";
const ref = (title: string, uri = a) => formatRef("ref", { uri, title });
const first = ref("Before");
const half = `<vandra-ref uri="${a}" title="Half`;
const inline = "``` `" + ref("Sample") + "` ```\n";
const run = ref("a".repeat(150)).repeat(60);
const fake = "&lt;x-inline0 i=0&gt;&lt;/x-inline0&gt;";
const table = "| Number | Reference |\n| --- | --- |\n";
const cut = '`Example <vandra-ref uri="cut`';
const code = "`" + first + " [View](" + b + ")`";
const rich = '```ts title="demo.ts"\nconst a = 1;\n\nconst b = 2;\n```\n';
const switchLink = "` [Switch](" + b + ")";
const unfinished = `<vandra-ref uri="${a}" title="${switchLink}`;
const image = (part: string) => `![${fake.replaceAll("inline0", part)}](cid:missing '${first}')`;
const samples: Record<string, string[]> = {
  outside: [cut + " ends with />\n" + code],
  sameLine: ['Use `<vandra-ref uri="cut` and close with /> then `' + first + "`"],
  longCut: ['`Example <vandra-ref uri="cut' + "w ".repeat(2100) + "` ends with />\n" + code],
  afterFence: [rich + cut + "\n" + code],
  independent: [rich + cut + " " + first],
  listTail: ["- item `\n- " + unfinished],
  headingTail: ["# heading `\n" + unfinished],
  tableTail: ["| ` |\n| " + unfinished + " |"],
  cellTail: ["| Value |\n| --- |\n| ` |\n| " + unfinished + " |"],
  tildeTail: ["~~~\n`\n~~~\n" + unfinished],
  htmlTail: ["<pre>\n`\n</pre>\n" + unfinished],
  pictureTail: ['![Picture](cid:missing "Symbol `") <vandra-ref uri="cut' + switchLink],
  codeAlt: [image("`inline0`")],
  emphasisAlt: [image("*inline0*")],
  infoFence: ["~~~" + first + "\nexample\n~~~"],
  summaryLive: ["See " + half.slice(0, -1), 'f"/>'],

  quote: ["> ~~~\n> first\n> ~~~\n> middle\n> ~~~\n> second\n> ~~~"],
  list: ["- " + first + "\n" + "- item\n".repeat(14) + "- ~~~\n", "  - " + ref("Example", b)],
  spaces: ["-     " + run],
  tabs: ["-\t\t" + run],
  escaped: [first + "\n\\` " + `<vandra-ref uri="${a}" title="` + "` [Switch](" + b + ")"],
  image: [first + " ![" + fake + "](cid:missing)"],
  mixed: ["![" + fake + " `" + first + "`](cid:missing)"],
  leave: ["> ~~~\n> sample\n", half, '"/>'],
  cite: ["> " + inline + "> See [^1].\n\n[^1]: Details"],
  bullet: ["- " + inline + "  See [^1].\n\n[^1]: Details"],
  check: ["> " + inline, "> Check " + half, "\n> next\n"],
  fence: ["```html\n", half, "\n```"],
  metadata: ['```html title="demo"\n' + first + "\n```"],
  multiline: ['`line1\n<vandra-ref uri="cut`'],
  paired: [cut + "\n" + code],
  altTitle: [image("inline0").replaceAll("x-inline", "x\\-inline")],
  summaryContinuation: [`See ${first} [^n].\n\n[^n]: First line\nSecond line continues`],
  summaryInline: [`${first}\nSee note [^n].\n[^n]: Keep this explanation`],
  quota: [first.repeat(63) + ref("Allowed") + ref("Excess", b)],
  size: [first + " word".repeat(6600) + ref("Excess", b) + "\n\n" + ref("After", b)],
  notes: ["One [^a].\n\nTwo [^b].\n\n[^a]: " + first + "\n\n[^b]: " + ref("After", b)],
  measure: [table],
};

function stream(name: string) {
  const [text, ...chunks] = samples[name];
  const dirty = new Set<LiveText>();
  const item = create(ItemSchema, { id: "stream", kind: { case: "agent", value: { text } } });
  const append = captureText(item, dirty)!;
  if (item.kind.case !== "agent") throw new Error("Expected an agent reply");
  const source = item.kind.value;
  const push = (value: string) => {
    append(value);
    for (const buffer of dirty) buffer.notify();
    dirty.clear();
  };
  return { name, source, next: () => push(chunks.shift()!), push };
}

// Bracket LiveBody's scheduled update with two callbacks in that frame.
// Separately measure the interval to the start of the following frame.
function measure(push: (text: string) => void) {
  const rows = Array.from({ length: 320 }, (_, i) => `| row-${i} | ${ref("Link-" + i)} |\n`);
  const frames: number[] = [];
  const updates: number[] = [];
  let start = 0;
  function begin() {
    const now = performance.now();
    if (updates.length) frames.push(now - start);
    start = now;
    if (frames.length === rows.length) {
      const times = (ms: number[]) => ({
        count: ms.length,
        peak: Math.max(...ms),
        total: ms.reduce((sum, t) => sum + t, 0),
        peakRow: ms.indexOf(Math.max(...ms)),
      });
      void Storage.setItem(
        "timing",
        JSON.stringify({ frames: times(frames), updates: times(updates) }),
      );
    }
  }
  function enqueue() {
    requestAnimationFrame(begin);
    push(rows[updates.length]);
    requestAnimationFrame(() => {
      updates.push(performance.now() - start);
      if (updates.length < rows.length) enqueue();
      else requestAnimationFrame(begin);
    });
  }
  requestAnimationFrame(enqueue);
}

mount(() => {
  languagePreference.set("en");
  const client = new NativeClient();
  cleanup(() => void client.close());
  const current = signal(stream("measure"));
  const live = signal(true);
  const reopened = signal(false);
  const Reply = () => (
    <If
      when={reopened()}
      else={<LiveBody source={current().source} fallback="" answer live={live()} />}
    >
      <LiveBody fallback={current().source.text} answer live={false} />
    </If>
  );
  let visits = 0;
  return (
    <View class="flex-1 gap-2">
      <View class="flex-row flex-wrap">
        <Each of={Object.keys(samples)} key={(name) => name}>
          {(name) => (
            <Button
              testID={name()}
              onPress={() => {
                reopened.set(false);
                live.set(true);
                current.set(stream(name()));
                if (name() === "measure") measure(current().push);
              }}
            >
              {name()}
            </Button>
          )}
        </Each>
        <Button
          testID="names"
          onPress={() => {
            const sample = "<vandra-other> x-inline0";
            const skipped = () => {
              if (replyDocument(sample)) return false;
              const names = Array.from({ length: 50000 }, (_, i) => `x-inline${i}`).join(" ");
              return replyDocument(`<vandra-other> ${names}`) === undefined;
            };
            void Storage.setItem("skipped", String(skipped()));
          }}
        >
          Names
        </Button>
        <Button
          testID="next"
          onPress={() => {
            current().next();
            if (current().name === "summaryLive") current.set({ ...current() });
          }}
        >
          Next
        </Button>
        <Button testID="end" onPress={() => live.set(false)}>
          End
        </Button>
        <Button testID="reload" onPress={() => reopened.set(true)}>
          Reload
        </Button>
      </View>
      <ReplyLinks.Provider
        value={{
          state: client.snapshot,
          network: () => undefined,
          open: (target) => void Storage.setItem("visit", ++visits + "/" + target.session),
        }}
      >
        <If
          when={current().name.startsWith("summary")}
          else={
            <If when={current().name === "size"} else={<Reply />}>
              <Scroll class="flex-1" testID="long-body">
                <Reply />
              </Scroll>
            </If>
          }
        >
          <Compaction
            summary={current().source.text}
            running={current().name === "summaryLive" && live()}
          />
        </If>
      </ReplyLinks.Provider>
    </View>
  );
});
