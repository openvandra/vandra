import {
  CodeBlock,
  CodeBlockActions,
  CodeBlockContent,
  CodeBlockHeader,
  CodeBlockRows,
  CodeBlockTitle,
  IconButton,
  Text,
} from "agentui/native";
import { batch, Clipboard, cleanup, effect, signal, View } from "nsh";
import { frameSnapshot } from "../client/frame-snapshot.ts";
import { liveText } from "../client/live-text.ts";
import { type ReplyBlock, ReplyFlow } from "../client/reply-flow.ts";
import { AnswerMarkdown, replyDocument } from "./AnswerMarkdown.tsx";
import { pendingRef } from "./replyRefs.ts";

type RowGroup = { first: number; text: string };

// Keep one scroll surface and gutter. Only a short run crosses the native
// bridge on a token; its already highlighted rows are keyed by line number.
function codeRuns(block: ReplyBlock) {
  const code = block.code!;
  const rows = signal<RowGroup[]>([]);
  const groups: RowGroup[] = [];
  let done = 0;
  const update = () => {
    const partial = block.partialCode();
    const count = code.lines.length + Number(partial !== undefined);
    const size = 64;
    groups.length = Math.floor(done / size);
    for (let i = groups.length * size; i < count; i += size) {
      const run = code.lines.slice(i, i + size);
      if (i + size >= count && partial !== undefined) run.push(partial);
      groups.push({ first: i + 1, text: run.join("\n") });
    }
    done = code.lines.length;
    rows.set(groups.slice());
  };
  const source = () => {
    const partial = block.partialCode();
    return (partial === undefined ? code.lines : [...code.lines, partial]).join("\n");
  };
  return { rows, source, update, language: code.language };
}

function FenceView(props: { code: ReturnType<typeof codeRuns> }) {
  const wrap = signal(false);
  const status = signal<"copy" | "copied" | "failed">("copy");
  let reset: ReturnType<typeof setTimeout> | undefined;
  cleanup(() => clearTimeout(reset));
  const copy = async () => {
    try {
      await Clipboard.writeText(props.code.source());
      status.set("copied");
    } catch {
      status.set("failed");
    }
    clearTimeout(reset);
    reset = setTimeout(() => status.set("copy"), 1500);
  };
  return (
    <CodeBlock>
      <CodeBlockHeader>
        <CodeBlockTitle>
          <Text size="xs" tone="muted">
            {props.code.language}
          </Text>
        </CodeBlockTitle>
        <CodeBlockActions>
          <IconButton
            icon="TextWrap"
            label={wrap() ? "Unwrap lines" : "Wrap lines"}
            onPress={() => wrap.set(!wrap())}
          />
          <IconButton
            icon={status() === "copied" ? "Tick02" : status() === "failed" ? "Alert02" : "Copy01"}
            label={
              status() === "copied" ? "Copied" : status() === "failed" ? "Copy failed" : "Copy code"
            }
            onPress={() => void copy()}
          />
        </CodeBlockActions>
      </CodeBlockHeader>
      <Each of={[wrap()]} key={(value) => Number(value)}>
        {(wrapped) => (
          <CodeBlockContent
            continuous
            lineNumbers
            gutterMin={16}
            wrap={wrapped()}
            onCopyAll={() => void copy()}
          >
            <Each of={props.code.rows()} key={(row) => row.first}>
              {(row) => (
                <CodeBlockRows
                  firstLine={row().first}
                  text={row().text}
                  language={props.code.language}
                />
              )}
            </Each>
          </CodeBlockContent>
        )}
      </Each>
    </CodeBlock>
  );
}

function slot(index: number, block: ReplyBlock) {
  const source = signal("");
  const held = signal<string | undefined>(undefined);
  const document = signal<ReplyBlock["document"]>(undefined);
  const runs = block.code ? codeRuns(block) : undefined;
  const update = (extra = "", prior = "") => {
    if (runs) runs.update();
    else {
      const text = block.markdown + extra;
      source.set(text);
      const tagged = block.document && replyDocument(prior + text);
      if (tagged && prior) tagged.blocks.shift();
      if (tagged && !block.document?.footnotes?.length) tagged.footnotes = [];
      document.set(tagged ?? block.document);
      // A pre-parsed footnote or an appended definition hides the live end
      // from Markdown. Hold only the pending URI, preserving the definitions.
      const tail = (block.document || block.suffix) && /`?vandra:[a-z0-9/-]*$/.exec(block.pending);
      held.set(tail ? block.raw.slice(0, -tail[0].length) + block.suffix + extra : undefined);
    }
  };
  return { index, block, source, document, held, runs, update };
}
type Slot = ReturnType<typeof slot>;

// The structural arrays change only on insertion/removal. Individual slots
// have their own signals so a growing last block cannot dirty its siblings.
function group(first: number) {
  return { first, items: signal<Slot[]>([]) };
}
function mountedBlocks() {
  const flow = new ReplyFlow();
  const groups: ReturnType<typeof group>[] = [];
  const visible = signal<typeof groups>([]);
  const entries: Slot[] = [];
  const size = 64;
  function paint(from: number) {
    const end = flow.blocks.length;
    let changed = entries.length !== end;
    entries.length = end;
    for (let i = from; i < end; i++) {
      const part = flow.blocks[i];
      if (entries[i]?.block !== part || !!entries[i].runs !== !!part.code) {
        entries[i] = slot(i, part);
        changed = true;
      }
      if (!part.document) entries[i].update();
    }
    // ReplyFlow numbers notes across paragraphs and emits them at the last
    // reader. Supply the same ordered definitions when parsing tagged notes.
    const readers: number[] = [];
    for (const i of flow.refreshed) {
      if (flow.blocks[i]?.document) readers.push(i);
      else if (i < from) entries[i]?.update();
    }
    readers.sort((a, b) => a - b);
    const notes = flow.blocks[readers.at(-1) ?? -1]?.document?.footnotes ?? [];
    const defs = new Map<string, string>();
    let prior = "";
    if (
      readers.length > 1 &&
      notes.length &&
      readers.some((i) => flow.blocks[i].markdown.includes("<vandra-"))
    ) {
      prior = notes.map((n) => "[^" + n.label + "]").join(" ") + "\n\n";
      for (const block of flow.blocks) {
        for (const [key, def] of block.definitions)
          if (key.startsWith("^") && !defs.has(key)) defs.set(key, def);
      }
    }
    for (const i of readers) {
      const part = flow.blocks[i];
      let extra = "";
      if (prior)
        for (const note of notes) {
          const key = "^" + note.label.trim().replace(/\s+/g, " ").toLowerCase();
          if (!part.labels.has(key) && !part.definitions.has(key) && defs.has(key))
            extra += "\n\n" + defs.get(key);
        }
      entries[i].update(extra, prior);
    }
    if (!changed) return;
    const count = Math.ceil(end / size);
    const resize = count !== groups.length;
    groups.length = count;
    for (let i = Math.floor(from / size); i < count; i++) {
      groups[i] ??= group(i * size);
      groups[i].items.set(entries.slice(i * size, (i + 1) * size));
    }
    if (resize) visible.set(groups.slice());
  }
  let pending = "";
  function ready(text: string, live: boolean) {
    pending = live ? pendingRef(text) : "";
    return text.slice(0, text.length - pending.length);
  }
  return {
    visible,
    append(suffix: string, live: boolean) {
      const text = ready(pending + suffix, live);
      if (text) paint(flow.append(text));
    },
    replace: (whole: string, live: boolean) => paint(flow.replace(ready(whole, live))),
  };
}

export function LiveBody(props: {
  source?: object;
  fallback: string;
  answer?: boolean;
  live?: boolean;
  onShowLocalPath?: (path: string) => void;
}) {
  const body = props.answer ? mountedBlocks() : undefined;
  const tail = signal("");
  let stop: (() => void) | undefined;
  effect(() => {
    stop?.();
    const buffer = liveText(props.source);
    const live = !!props.live;
    if (!body) tail.set(buffer ? buffer.tail() : props.fallback);
    else {
      const text = buffer ? buffer.full() : props.fallback;
      batch(() => body.replace(text, live));
    }
    if (!buffer) return;
    let cursor = buffer.cursor;
    const frames = frameSnapshot<number>(() => {
      if (!body) tail.set(buffer.tail());
      else {
        const suffix = buffer.since(cursor);
        cursor = buffer.cursor;
        batch(() => body.append(suffix, live));
      }
    });
    const unsubscribe = buffer.subscribe(() => frames.update(buffer.cursor));
    stop = () => {
      unsubscribe();
      frames.close();
    };
  });
  cleanup(() => stop?.());
  if (!body)
    return (
      <View selectable>
        <Text>{tail()}</Text>
      </View>
    );
  // ReplyFlow mounts each Markdown block as its own TextView; a single outer
  // selectable View lets selection span across paragraphs and code fences.
  return (
    <View selectable class="gap-3">
      <Each of={body.visible()} key={(g) => g.first}>
        {(g) => (
          <View class="gap-3">
            <Each of={g().items()} key={(entry) => entry.index}>
              {(entry) => (
                <If
                  when={entry().runs}
                  else={
                    <AnswerMarkdown
                      text={
                        entry().held() !== undefined && props.live
                          ? entry().held()!
                          : entry().source()
                      }
                      document={
                        entry().held() !== undefined && props.live ? undefined : entry().document()
                      }
                      streaming={
                        !entry().source().endsWith("\n") &&
                        (!entry().source().includes("|") || entry().source().includes("vandra:")) &&
                        !!props.live
                      }
                      onShowLocalPath={props.onShowLocalPath}
                    />
                  }
                >
                  <FenceView code={entry().runs!} />
                </If>
              )}
            </Each>
          </View>
        )}
      </Each>
    </View>
  );
}
