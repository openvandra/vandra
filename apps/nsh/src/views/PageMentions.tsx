import {
  AgentAppProjectSection,
  FieldError,
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
  SearchHighlight,
  Text,
} from "agentui/native";
import { relative } from "../shared/relativeTime.ts";
import { AgentMark } from "./AgentMark.tsx";
import { sharedText, t } from "./messages.ts";

export type PageMention = {
  id: string;
  title: string;
  agent?: string;
  excerpt: string;
  atMs?: number;
  target: { session: string } | { past: string };
};

export type PageMentionsAnswer = {
  query: string;
  rows: readonly PageMention[];
  partial?: boolean;
  error?: string;
};

// PageMentions follows a page's own lists while it is searched: what was
// said that mentions query, why the Node could not tell, or, where the
// page's titles show none either, that nothing matches.
export function PageMentions(props: {
  query: string;
  mentions?: PageMentionsAnswer;
  // titles is how many rows the page still shows for query.
  titles: number;
  onOpen?: (mention: PageMention) => void;
}) {
  const query = () => props.query.trim();
  return (
    <If when={query() && props.mentions?.query === query()}>
      <If when={props.mentions?.error}>
        <FieldError>{props.mentions?.error ?? ""}</FieldError>
      </If>
      <If when={props.mentions?.partial}>
        <Text size="sm" tone="muted">
          {sharedText("search.partial")}
        </Text>
      </If>
      <If when={props.mentions?.rows.length}>
        <AgentAppProjectSection title={sharedText("search.mentions")}>
          <ItemGroup>
            <Each of={props.mentions?.rows ?? []} key={(row) => row.id}>
              {(row) => (
                <Item
                  pressable={!!props.onOpen}
                  size="compact"
                  onPress={props.onOpen ? () => props.onOpen?.(row()) : undefined}
                >
                  <If when={row().agent}>
                    <ItemMedia variant="icon">
                      <AgentMark id={row().agent!} />
                    </ItemMedia>
                  </If>
                  <ItemContent>
                    <ItemTitle text={row().title || t("session.untitled")} />
                    <ItemDescription>
                      <SearchHighlight terms={[query()]}>{row().excerpt}</SearchHighlight>
                    </ItemDescription>
                  </ItemContent>
                  <If when={row().atMs}>
                    <ItemMeta>{row().atMs ? relative(row().atMs!) : ""}</ItemMeta>
                  </If>
                </Item>
              )}
            </Each>
          </ItemGroup>
        </AgentAppProjectSection>
      </If>
      <If when={!props.mentions?.error && !props.mentions?.rows.length && props.titles === 0}>
        <Text tone="muted" size="sm">
          {sharedText("search.noMatches")}
        </Text>
      </If>
    </If>
  );
}
