import type { Session } from "@vandra/app";
import { CopyButton, Icon, Markdown, MessageMention, MessageMentionLabel } from "agentui/native";
import { computed, context, effect, signal, View } from "nsh";
import type { TextView } from "nsh/base";
import { localLinkPath, localPathKind } from "../../../web/src/sessions/localLinkPath.ts";
import type { Snapshot } from "../client/client.ts";
import {
  replyNode,
  replyRow,
  replySession,
  type SessionDestination,
} from "../client/native-links.ts";
import type { NetworkStore } from "../client/network-store.ts";
import { AgentMark } from "./AgentMark.tsx";
import { sharedText } from "./messages.ts";

type ReplyNavigation = {
  state: Snapshot;
  network: () => NetworkStore | undefined;
  open: (target: SessionDestination) => void;
};

export const ReplyLinks = context<ReplyNavigation | undefined>(undefined);

// The renderer receives only the URL and written words. Keep the row
// subscription inside the mention, outside Markdown's document computation.
function ConversationLink(props: {
  links?: ReplyNavigation;
  target: SessionDestination;
  text: string;
}) {
  const links = props.links;
  const row = signal<Session | undefined>(undefined);
  if (links) {
    const node = computed(() => {
      const key = replyNode(props.target, links.state);
      return key ? links.network()?.node(key) : undefined;
    });
    effect(() => {
      const store = node();
      if (!store) {
        row.set(replyRow(props.target, links.state));
        return;
      }
      return store.sessions.watchRow(props.target.session, (value) => row.set(value), true);
    });
  }
  const title = () => props.text || row()?.title || sharedText("session.untitled");
  return (
    <MessageMention label={title()} pressable={!!links} onPress={() => links?.open(props.target)}>
      <AgentMark id={row()?.agent ?? ""} />
      <MessageMentionLabel>{title()}</MessageMentionLabel>
    </MessageMention>
  );
}

const linkProtocols = ["vandra"];

function chipUrls(text: string, paths: boolean) {
  const urls = new Set<string>();
  if (paths && text.includes("](")) {
    for (const [, url] of text.matchAll(/\]\(([^)\s]+)\)/g)) {
      if (localLinkPath(url)) urls.add(url);
    }
  }
  if (text.includes("vandra://")) {
    for (const [url] of text.matchAll(/vandra:\/\/networks\/[a-z0-9/-]+/g)) {
      const value = url.replace(/\/+$/, "");
      if (!urls.has(value) && replySession(value)) urls.add(value);
    }
  }
  return Array.from(urls);
}

export function AnswerMarkdown(props: {
  text: string;
  document?: ReturnType<typeof TextView.parse>;
  streaming: boolean;
  compact?: boolean;
  onShowLocalPath?: (path: string) => void;
}) {
  const links = ReplyLinks();
  // A mention can change its name without changing any URLs in this block.
  let cached: { text: string; paths: boolean; urls: string[] } | undefined;
  const urls = computed(() => {
    const text = props.text;
    const paths = !props.compact;
    if (!cached || cached.text !== text || cached.paths !== paths)
      cached = { text, paths, urls: chipUrls(text, paths) };
    return cached.urls;
  });
  return (
    <Markdown
      continuous
      document={props.document}
      streaming={props.streaming}
      links="report"
      chipsOnly
      linkProtocols={linkProtocols}
      chipUrls={urls()}
      renderLink={({ url, text }) => {
        const target = replySession(url);
        if (target)
          return (
            <ConversationLink
              links={links}
              target={target}
              text={text === url ? "" : text.trim()}
            />
          );
        const path = localLinkPath(url);
        if (!path) return text;
        const kind = localPathKind(path);
        return (
          <View class="flex-row items-center gap-1">
            <MessageMention
              pressable={!!props.onShowLocalPath}
              onPress={props.onShowLocalPath ? () => props.onShowLocalPath?.(path) : undefined}
            >
              <Icon
                name={kind === "folder" ? "Folder01" : kind === "app" ? "AppWindowMac" : "File01"}
                size="sm"
              />
              <MessageMentionLabel>{text}</MessageMentionLabel>
            </MessageMention>
            <CopyButton
              value={path}
              size="xs"
              labels={{
                copy: sharedText("session.copyPath"),
                copied: sharedText("devices.copied"),
                failed: sharedText("devices.copyFailed"),
              }}
            />
          </View>
        );
      }}
    >
      {props.text}
    </Markdown>
  );
}
