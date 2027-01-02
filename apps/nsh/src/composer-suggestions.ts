import { formatRef, sessionUri } from "@vandra/app";
import {
  type ComposerPart,
  type ComposerSuggestion,
  composerText,
  type JsComposerChip,
} from "agentui/native";
import { cleanup, computed, signal } from "nsh";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { fileSuggestions } from "./file-suggestions.ts";
import { mentionStatus } from "./mention-status.ts";
import { mentionFileList, mentionSuggestions } from "./views/mentionSuggestions.ts";

export function composerMessage(value: ComposerPart[]): string {
  return composerText(
    value.map((part): string | JsComposerChip => {
      const mention = part.mention;
      if (part.attachment) return { ...part.attachment, type: "attachment" };
      if (part.link)
        return { type: "link", url: part.link.url, title: part.link.title ?? undefined };
      if (part.quote)
        return { type: "quote", text: part.quote.text, source: part.quote.source ?? undefined };
      if (!mention) return part.text ?? "";
      const text = mention.id.startsWith("<vandra-")
        ? mention.id
        : `${mention.trigger}${mention.id}`;
      return text;
    }),
  );
}

// sentComposerMessage clears whitespace-only text so file-only messages do not
// carry stray spaces or newlines into transcripts or agent prompts.
export function sentComposerMessage(value: ComposerPart[]): string {
  const text = composerMessage(value);
  return text.trim() === "" ? "" : text;
}

/** The first count of rows that fit, without looking at the rest. */
function first<T>(rows: readonly T[], count: number, fits: (row: T) => boolean): T[] {
  const found: T[] = [];
  for (const row of rows) {
    if (found.length === count) break;
    if (fits(row)) found.push(row);
  }
  return found;
}

export function composerSuggestions(
  client: NativeClient,
  snapshot: () => Snapshot,
  onStart?: () => void,
) {
  const query = signal<string | null>(null);
  const path = signal<readonly string[]>([]);
  const nodes = signal(client.mentions.nodes);
  cleanup(client.mentions.watch(nodes.set));
  cleanup(() => client.mentions.close());
  const files = fileSuggestions(
    (text) => client.findFiles(text),
    () => !!snapshot().selected,
  );
  const projection = computed(() => {
    const state = snapshot();
    const session = state.sessions.find((s) => s.id === state.selected);
    const agent = state.agents.find((a) => a.id === session?.agent);
    const offered = state.offeredCommands.get(state.selected)?.commands ?? agent?.commands ?? [];
    const list =
      agent?.compact && !offered.some((c) => c.name === "compact")
        ? [{ name: "compact", description: "Compact context", argumentHint: "" }, ...offered]
        : offered;
    const commands: ComposerSuggestion[] = list.slice(0, 50).map((command) => ({
      trigger: "/",
      id: command.name,
      label: command.name,
      detail: command.argumentHint || command.description,
    }));
    const conversations: ComposerSuggestion[] =
      state.networkId && state.nodeResourceId
        ? [
            { id: state.nodeResourceId, name: state.nodeName, sessions: state.sessions },
            ...nodes().filter((node) => node.id !== state.nodeResourceId),
          ]
            .flatMap((node) =>
              first(
                node.sessions,
                50,
                (s) =>
                  !(s.id === state.selected && node.id === state.nodeResourceId) && !s.unlisted,
              ).map((session) => ({ session, node })),
            )
            .slice(0, 50)
            .map(({ session: s, node }) => {
              const title = s.title || "New conversation";
              return {
                trigger: "@",
                label: title,
                id: formatRef("ref", {
                  uri: sessionUri(
                    Uint8Array.from(state.networkId.match(/../g) ?? [], (byte) =>
                      Number.parseInt(byte, 16),
                    ),
                    node.id,
                    s.id,
                  ),
                  title,
                  agent: s.agent,
                  project: s.cwd.split("/").at(-1) ?? "",
                  node: node.name,
                }),
                detail: node.name,
              };
            })
        : [];
    return {
      conversations,
      items: mentionSuggestions({
        start: onStart,
        query: query(),
        path: path(),
        commands,
        conversations: state.networkId && state.nodeResourceId ? conversations : undefined,
        files: state.selected ? files.items() : undefined,
      }),
    };
  });
  const searchFiles = () => {
    const text = query();
    const list = path()[0];
    files.query(
      text !== null && (list === mentionFileList || (!list && text !== "")) ? text : null,
    );
  };
  return {
    items: () => projection().items,
    query: (text: string | null) => {
      query.set(text);
      if (text === null) path.set([]);
      searchFiles();
      if (text !== null) void client.mentions.open();
    },
    path: (next: string[]) => {
      path.set(next);
      searchFiles();
    },
    status: () => mentionStatus(query(), path(), projection().conversations, files.status()),
  };
}
