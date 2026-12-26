import { BubbleChatAddIcon, BubbleChatIcon, File01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { type FoundFiles, findFiles } from "@vandra/app";
import { createContext, useContext, useEffect, useState } from "react";
import { type ComposerSuggestion, ComposerSuggestions } from "@/components/composer";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { conversationItems, type MentionConversation } from "./conversationSuggestions.ts";
import { fileItem, latestQuery } from "./fileSuggestions.ts";
import { StartOpener } from "./StartPicker.tsx";
import { BridgeNodes } from "./useBridging.ts";

// MentionConversations are the conversations a message can mention, and
// current the one it is written in, which it does not.
export const MentionConversations = createContext<{
  conversations: readonly MentionConversation[];
  current?: string | undefined;
}>({ conversations: [] });

type Where = { sessionId: string } | { cwd: string } | null;
type Props = {
  client: Pick<Remote, "query">;
  where: Where;
  // conversations says whether conversations are offered: not to a guest,
  // whose agent is in another Network and cannot read them.
  conversations?: boolean;
  // node is the key of the Node the message is written on, where new
  // conversations it mentions start.
  node?: string | undefined;
};

// The lists an item opens.
// NEW opens the picker of a new conversation instead.
const NEW = "vandra-new";
const CONVERSATIONS = "vandra-list:conversations";
const FILES = "vandra-list:files";
const icon = (i: Parameters<typeof HugeiconsIcon>[0]["icon"]) => (
  <HugeiconsIcon icon={i} strokeWidth={2} />
);

// MentionSuggestions lists, after an "@", the conversations and then the
// files under a session's or a project's directory that match what follows
// it; one picked becomes a mention of it. Without a directory there are no
// files. A new directory starts afresh.
export function MentionSuggestions({ client, where, conversations = true, node }: Props) {
  const key =
    where === null
      ? "none"
      : "sessionId" in where
        ? `session:${where.sessionId}`
        : `cwd:${where.cwd}`;
  return (
    <DirectorySuggestions
      key={key}
      client={client}
      where={where}
      conversations={conversations}
      node={node}
    />
  );
}

function DirectorySuggestions({ client, where, conversations: offered, node }: Props) {
  const { conversations, current } = useContext(MentionConversations);
  const [path, setPath] = useState<ComposerSuggestion[]>([]);
  const list = path.at(-1)?.id;
  const openStart = useContext(StartOpener);
  const startCwd = useStartCwd(node, where);
  const [latest] = useState(latestQuery);
  const [query, setQuery] = useState<{ text: string } | null>(null);
  const [answer, setAnswer] = useState<FoundFiles>();
  const masked = useMasking();
  const [error, setError] = useState("");
  const sessionId = where && "sessionId" in where ? where.sessionId : undefined;
  const cwd = where && "cwd" in where ? where.cwd : undefined;
  const files = where !== null;
  const top = list === undefined;
  const findsFiles = query !== null && files && (list === FILES || (top && query.text !== ""));
  useEffect(() => {
    if (!findsFiles || query === null) return;
    const current = latest.next(query.text);
    const timer = setTimeout(() => {
      findFiles(client, sessionId !== undefined ? { sessionId } : { cwd: cwd! }, query.text).then(
        (out) => {
          if (!current()) return;
          setAnswer(out);
        },
        (e: unknown) => {
          if (!current()) return;
          setError(
            e instanceof Failure && e.code === "not_found"
              ? t("files.notFound")
              : e instanceof Failure && e.code === "invalid"
                ? t("files.invalidFolder")
                : t("files.findFailed", { error: e instanceof Error ? e.message : String(e) }),
          );
        },
      );
    }, 100);
    return () => {
      latest.next(null);
      clearTimeout(timer);
    };
  }, [client, sessionId, cwd, findsFiles, query, latest]);
  const text = query?.text ?? "";
  const mentioned =
    query === null || !offered || !(top || list === CONVERSATIONS)
      ? []
      : conversationItems(conversations, text, current);
  const found = mentioned.length > 0;
  const fileItems = !findsFiles
    ? []
    : (answer?.files.map((f) => ({
        ...fileItem(f),
        ...(offered && top ? { group: t("mentions.files") } : {}),
      })) ?? []);
  const lists: ComposerSuggestion[] = [
    ...(openStart
      ? [
          {
            id: NEW,
            label: t("mentions.newConversation"),
            icon: icon(BubbleChatAddIcon),
            execute: true,
          },
        ]
      : []),
    ...(offered
      ? [
          {
            id: CONVERSATIONS,
            label: t("mentions.conversations"),
            icon: icon(BubbleChatIcon),
            opens: true,
          },
        ]
      : []),
    ...(files
      ? [{ id: FILES, label: t("mentions.files"), icon: icon(File01Icon), opens: true }]
      : []),
  ];
  // With nothing typed, the first list is the kinds, if there is a choice.
  const kinds = top && text === "" && lists.length > 1;
  const items: ComposerSuggestion[] =
    query === null
      ? []
      : kinds
        ? lists
        : list === CONVERSATIONS
          ? mentioned.map(({ group: _, ...item }) => item)
          : list === FILES
            ? fileItems
            : [...mentioned, ...fileItems];
  return (
    <ComposerSuggestions
      trigger="@"
      items={items}
      path={path}
      onPathChange={setPath}
      onExecute={(item) => item.id === NEW && openStart?.(startCwd)}
      onQueryChange={(text) => {
        if (text === null) setPath([]);
        latest.next(null);
        setQuery(text === null ? null : { text });
        setAnswer(undefined);
        setError("");
      }}
      // Conversations show while files are still being found, or not found.
      loading={findsFiles && !found && !answer && !error}
      error={found ? "" : privateText(error, masked)}
      label={
        !offered ? t("files.label") : files ? t("mentions.label") : t("mentions.conversations")
      }
      messages={{
        loading: t("files.loading"),
        empty: files ? t("files.empty") : t("mentions.empty"),
        count: (n) =>
          t(answer?.partial ? "files.partial" : offered ? "mentions.count" : "files.count", {
            n,
          }),
      }}
    />
  );
}

// useStartCwd is the directory a new conversation a message on Node key
// mentions starts in: the message's own.
function useStartCwd(key: string | undefined, where: Where): string {
  const { models } = useContext(BridgeNodes);
  if (where === null) return "";
  if ("cwd" in where) return where.cwd;
  return (key && models.get(key)?.sessions.find((s) => s.id === where.sessionId)?.cwd) ?? "";
}
