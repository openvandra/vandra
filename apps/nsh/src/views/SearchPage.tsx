import {
  AgentAppPage,
  Alert,
  AlertDescription,
  Button,
  Empty,
  EmptyHeader,
  EmptyTitle,
  FieldError,
  Input,
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemSkeleton,
  ItemTitle,
  SearchHighlight,
  SkeletonGroup,
  Text,
} from "agentui/native";
import { View } from "nsh";
import { relative } from "../shared/relativeTime.ts";
import { AgentMark } from "./AgentMark.tsx";
import { sharedText, t } from "./messages.ts";

export type SearchResult = {
  id: string;
  node: string;
  // machine names the machine where several were searched.
  machine?: string;
  agent?: string;
  title: string;
  excerpt?: string;
  matches?: number;
  target?: { session: string } | { past: string };
  atMs?: number;
};

const skeletons = ["w-2/5", "w-3/5", "w-1/3"];

// SearchPage finds the conversations that mention some text, in what was
// said or in their titles, on every machine searched.
export function SearchPage(props: {
  query: string;
  // resultQuery is the text the rows, partial and error answer.
  resultQuery?: string;
  rows: readonly SearchResult[];
  partial?: boolean;
  status?: string[];
  onMore?: () => void;
  error?: string;
  onQuery: (query: string) => void;
  onOpen?: (result: SearchResult) => void;
}) {
  const asked = () => props.query.trim();
  const current = () => !!asked() && props.resultQuery === asked();
  return (
    <AgentAppPage title={sharedText("search.title")}>
      <View class="gap-4">
        <View
          onKeyDown={(event) => {
            if (event.key === "Escape" && props.query) props.onQuery("");
          }}
        >
          <Input
            testID="search-query"
            ref={(input) => input.focus()}
            accessibilityLabel={sharedText("search.label")}
            placeholder={sharedText("search.placeholder")}
            value={props.query}
            onValueChange={(event) => props.onQuery(event.value.slice(0, 256))}
          />
        </View>
        <Each of={props.status ?? []}>
          {(line) => (
            <Text size="sm" tone="muted">
              {line()}
            </Text>
          )}
        </Each>
        <If when={current() && props.error}>
          <FieldError>{props.error ?? ""}</FieldError>
        </If>
        <If when={asked() && !current()}>
          <SkeletonGroup label={sharedText("search.title")}>
            <ItemGroup>
              <Each of={skeletons}>
                {(width) => <ItemSkeleton size="compact" media="icon" title={width()} />}
              </Each>
            </ItemGroup>
          </SkeletonGroup>
        </If>
        <If when={current() && !props.error && props.partial}>
          <Alert>
            <AlertDescription>{sharedText("search.partial")}</AlertDescription>
          </Alert>
        </If>
        <If when={current() && !props.error && !props.status?.length && !props.rows.length}>
          <Empty>
            <EmptyHeader>
              <EmptyTitle>{sharedText("search.none")}</EmptyTitle>
            </EmptyHeader>
          </Empty>
        </If>
        <If when={current() && props.rows.length > 0}>
          <ItemGroup columns={2}>
            <Each of={props.rows} key={(row) => `${row.node}:${row.id}`}>
              {(row) => (
                <Item
                  pressable={!!(row().target && props.onOpen)}
                  size="compact"
                  onPress={row().target && props.onOpen ? () => props.onOpen?.(row()) : undefined}
                >
                  <If when={row().agent}>
                    <ItemMedia variant="icon">
                      <AgentMark id={row().agent!} />
                    </ItemMedia>
                  </If>
                  <ItemContent>
                    <ItemTitle text={row().title || t("session.untitled")} />
                    <If when={row().excerpt}>
                      <ItemDescription>
                        <SearchHighlight terms={[asked()]}>{row().excerpt ?? ""}</SearchHighlight>
                      </ItemDescription>
                    </If>
                  </ItemContent>
                  <If when={row().machine}>
                    <ItemMeta hideBelow="md">{row().machine ?? ""}</ItemMeta>
                  </If>
                  <If when={(row().matches ?? 0) > 1}>
                    <ItemMeta hideBelow="md">
                      {sharedText("search.matches").replace("{n}", String(row().matches))}
                    </ItemMeta>
                  </If>
                  <If when={row().atMs}>
                    <ItemMeta>{row().atMs ? relative(row().atMs!) : ""}</ItemMeta>
                  </If>
                </Item>
              )}
            </Each>
          </ItemGroup>
          <If when={props.onMore}>
            <Button variant="ghost" onPress={() => props.onMore?.()}>
              Show more results
            </Button>
          </If>
        </If>
      </View>
    </AgentAppPage>
  );
}
