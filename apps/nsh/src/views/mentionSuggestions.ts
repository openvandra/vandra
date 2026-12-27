import type { ComposerSuggestion } from "agentui/native";
import { sharedText } from "./messages.ts";

export type MentionSuggestion = ComposerSuggestion & { execute?: () => void };

export const mentionConversationList = "vandra-list:conversations";
export const mentionFileList = "vandra-list:files";

/** Compose the Node-supplied results without changing their ids or execution callbacks. */
export function mentionSuggestions(props: {
  start?: () => void;
  query?: string | null;
  path?: readonly string[];
  commands: readonly ComposerSuggestion[];
  conversations?: readonly ComposerSuggestion[];
  files?: readonly ComposerSuggestion[];
}): MentionSuggestion[] {
  const startLabel = sharedText("mentions.newConversation");
  const start =
    !props.query || startLabel.toLowerCase().includes(props.query.toLowerCase())
      ? props.start
      : undefined;
  const kinds = Number(!!props.start) + Number(!!props.conversations) + Number(!!props.files);
  if (kinds === 1 && !props.start) {
    return [...(props.conversations ?? props.files ?? []), ...props.commands];
  }
  const grouped = !!props.query && !props.path?.length;
  const conversations = props.conversations?.map((item) =>
    grouped ? { ...item, group: sharedText("mentions.conversations") } : item,
  );
  const files = props.files?.map((item) =>
    grouped ? { ...item, group: sharedText("mentions.files") } : item,
  );
  return [
    ...(start
      ? [
          {
            trigger: "@",
            id: "vandra-new",
            label: startLabel,
            icon: "BubbleChatAdd" as const,
            execute: start,
          },
        ]
      : []),
    ...(conversations
      ? [
          {
            trigger: "@",
            id: mentionConversationList,
            label: sharedText("mentions.conversations"),
            icon: "BubbleChat" as const,
            opens: conversations,
          },
        ]
      : []),
    ...(files
      ? [
          {
            trigger: "@",
            id: mentionFileList,
            label: sharedText("mentions.files"),
            icon: "File01" as const,
            opens: files,
          },
        ]
      : []),
    ...props.commands,
  ];
}
