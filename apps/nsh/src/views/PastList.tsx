import type { PastSession } from "@vandra/app";
import {
  Button,
  Icon,
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
  MessageError,
} from "agentui/native";
import { effect, signal, View } from "nsh";
import { sharedText, t } from "./messages.ts";

export type ProjectRestoreFailure = {
  readonly nodeId: string;
  readonly path: string;
  readonly sessionId: string;
  readonly message: string;
};

export function ProjectRestoreBanners(props: {
  failures: readonly ProjectRestoreFailure[];
  retryingIds?: ReadonlySet<string>;
  onRetry?: (failure: ProjectRestoreFailure) => void;
  onOpenSession?: (sessionId: string) => void;
  onDismiss?: (failure: ProjectRestoreFailure) => void;
}) {
  return (
    <Each of={props.failures} key={(failure) => `${failure.nodeId}:${failure.sessionId}`}>
      {(failure) => (
        <MessageError
          title={t("archive.restoreProjectFailed")}
          description={`${failure().path}: ${failure().message}`}
          action={
            <View class="flex-row flex-wrap items-center gap-1">
              <If when={props.onRetry}>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={props.retryingIds?.has(`${failure().nodeId}:${failure().sessionId}`)}
                  onPress={() => props.onRetry?.(failure())}
                >
                  {t("archive.retryRestoreProject")}
                </Button>
              </If>
              <If when={props.onOpenSession}>
                <Button
                  variant="ghost"
                  size="sm"
                  onPress={() => props.onOpenSession?.(failure().sessionId)}
                >
                  {t("archive.openConversation")}
                </Button>
              </If>
              <If when={props.onDismiss}>
                <Button variant="ghost" size="sm" onPress={() => props.onDismiss?.(failure())}>
                  Dismiss
                </Button>
              </If>
            </View>
          }
        />
      )}
    </Each>
  );
}

const DEFAULT_PAGE_SIZE = 30;

export function PastList(props: {
  entries: readonly PastSession[];
  pageSize?: number;
  resetKey?: string;
  busy?: boolean;
  unarchivingIds?: ReadonlySet<string>;
  onOpen?: (entry: PastSession) => void;
  onUnarchive?: (entry: PastSession) => void;
  onFork?: (entry: PastSession) => void;
}) {
  const step = props.pageSize ?? DEFAULT_PAGE_SIZE;
  const limit = signal(step);
  let lastReset = props.resetKey;
  effect(() => {
    const next = props.resetKey;
    if (next === lastReset) return;
    lastReset = next;
    limit.set(step);
  });
  return (
    <>
      <ItemGroup>
        <Each of={props.entries.slice(0, limit())} key={(p) => p.id}>
          {(entry) => {
            const unarchiving = () =>
              Boolean(entry().session && props.unarchivingIds?.has(entry().session));
            const rowBusy = () => Boolean(props.busy || unarchiving());
            return (
              <Item
                pressable={!!(props.onOpen && !rowBusy())}
                size="compact"
                onPress={props.onOpen && !rowBusy() ? () => props.onOpen?.(entry()) : undefined}
              >
                <ItemContent>
                  <ItemTitle text={entry().title || t("session.untitled")} />
                  <ItemDescription>
                    {[
                      entry().branch ||
                        (entry().checkout ? entry().cwd.split(/[\\/]/).filter(Boolean).at(-1) : ""),
                      entry().removed
                        ? sharedText(entry().checkout ? "removed.worktree" : "removed.title")
                        : "",
                      entry().updatedMs ? new Date(Number(entry().updatedMs)).toLocaleString() : "",
                    ]
                      .filter(Boolean)
                      .join(" · ")}
                  </ItemDescription>
                </ItemContent>
                <If
                  when={
                    (Boolean(entry().session) && Boolean(props.onUnarchive)) ||
                    (Boolean(entry().native) && Boolean(props.onFork))
                  }
                >
                  <ItemActions>
                    <If when={entry().session && props.onUnarchive}>
                      <Button
                        variant="outline"
                        size="sm"
                        disabled={rowBusy()}
                        onPress={() => props.onUnarchive?.(entry())}
                      >
                        <Icon name="Undo02" />
                        {t("archive.unarchive")}
                      </Button>
                    </If>
                    <If when={entry().native && props.onFork}>
                      <Button
                        variant="ghost"
                        size="sm"
                        disabled={rowBusy()}
                        onPress={() => props.onFork?.(entry())}
                      >
                        {sharedText("past.fork")}
                      </Button>
                    </If>
                  </ItemActions>
                </If>
              </Item>
            );
          }}
        </Each>
      </ItemGroup>
      <If when={props.entries.length > limit()}>
        <Button variant="ghost" size="xs" onPress={() => limit.set(limit() + step)}>
          {t("past.showMore")}
        </Button>
      </If>
    </>
  );
}
