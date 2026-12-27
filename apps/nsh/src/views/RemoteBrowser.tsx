import {
  Browser,
  type BrowserConsoleMessage,
  type BrowserNetworkRequest,
  type BrowserPage,
  type BrowserRef,
  type BrowserRemote,
  type BrowserRemoteInput,
  type BrowserState,
  BrowserTabBar,
  type BrowserWebView,
  Button,
  Text,
} from "agentui/native";
import { type JSX, View } from "nsh";
import { BrowserInstall, type BrowserInstallState } from "./BrowserInstall.tsx";
import {
  type BrowserMediaChoice,
  BrowserMediaPrompt,
  type BrowserMediaRequest,
} from "./BrowserMediaPrompt.tsx";
import { sharedText, t } from "./messages.ts";

export type RemoteBrowserPage = { title: string; url: string };
export type RemoteBrowserTab = {
  id: string;
  pages: readonly RemoteBrowserPage[];
  index: number;
  pane?: string;
  remote?: BrowserRemote;
  running?: boolean;
  error?: string;
  console?: readonly BrowserConsoleMessage[];
  network?: readonly BrowserNetworkRequest[];
};
export type RemoteBrowserLayout = {
  tabs: readonly { id: string; pane?: string; pages: RemoteBrowserPage[]; index: number }[];
  active: string | null;
  panes?: { id: string; active: string | null }[];
};
export type RemoteBrowserCommand = {
  tab: string;
  phase: "pending" | "uncertain" | "failed";
  error?: string;
  checking?: boolean;
};

/** Layout changes are intents; the caller owns Node navigation and the resulting state. */
let nextBar = 0;

export function RemoteBrowser(props: {
  renderTabBar?: (bar: () => JSX.Element) => JSX.Element;
  actions?: JSX.Element;
  tabAppearance?: "line" | "titlebar";
  tabs: readonly RemoteBrowserTab[];
  active: string | null;
  panes?: { id: string; active: string | null }[];
  commands?: readonly RemoteBrowserCommand[];
  onAdoptCurrentTabs?: () => void;
  onCheckCommand?: (tab: string) => void;
  installation?: BrowserInstallState;
  onInstall?: () => void;
  onCheckInstall?: () => void;
  mediaRequest?: BrowserMediaRequest;
  onMediaAnswer?: (
    tab: string,
    id: string,
    choice: { audio?: BrowserMediaChoice; video?: BrowserMediaChoice } | null,
  ) => void;
  onMediaPickFile?: (
    tab: string,
    id: string,
    kind: "audio" | "video",
  ) => Promise<{ id: string; name: string } | undefined>;
  onCheckMedia?: (tab: string, id: string) => void;
  onDismissMedia?: () => void;
  onAbandonMedia?: (tab: string, id: string) => void;
  onLayout: (layout: RemoteBrowserLayout) => void;
  onNavigate?: (
    tab: string,
    page: RemoteBrowserPage,
    action: "address" | "back" | "forward",
  ) => void;
  onNew?: () => void;
  onReload: (tab: string) => void;
  onInput: (tab: string, input: BrowserRemoteInput) => void;
  onCopy?: (tab: string, action: "copy" | "cut") => Promise<string | undefined>;
  renderRemoteSurface?: (surface: { key: string }) => JSX.Element;
  onTakeOver?: (tab: string) => void;
  onAskAgent?: (tab: string, message: BrowserConsoleMessage) => void;
  onRefreshNetwork?: (tab: string) => void;
  onViewChange?: (tab: string, view: BrowserWebView) => void;
}) {
  const blocked = (tab: string) =>
    props.commands?.some((command) => command.tab === tab && command.phase !== "failed");
  const pageId = (tab: string, index: number) => JSON.stringify([tab, index]);
  const owner = (page: BrowserPage) =>
    props.tabs.find((tab) => page.id === pageId(tab.id, tab.index))?.id;
  const state = (): BrowserState => ({
    tabs: props.tabs.map((tab) => ({
      id: tab.id,
      pane: tab.pane,
      index: tab.index,
      pages: tab.pages.map((page, index) => ({
        id: pageId(tab.id, index),
        title: page.title,
        location: page.url,
        content: page.url
          ? {
              type: "web",
              web: {
                url: page.url,
                remote: index === tab.index ? (tab.remote ?? {}) : {},
                running: index === tab.index && tab.remote ? tab.running : false,
                error: index === tab.index ? tab.error : undefined,
                console: index === tab.index ? tab.console?.slice() : undefined,
                network: index === tab.index ? tab.network?.slice() : undefined,
              },
            }
          : { type: "start" },
      })),
    })),
    active: props.active,
    panes: props.panes,
  });
  let browser: BrowserRef | undefined;
  const barId = props.renderTabBar ? `remote-tabs-${++nextBar}` : undefined;
  const update = (next: BrowserState) => {
    const layout = {
      tabs: (next.tabs ?? []).map((tab) => ({
        id: tab.id,
        pane: tab.pane ?? undefined,
        index: tab.index ?? 0,
        pages: (tab.pages ?? []).map((page) => ({ title: page.title, url: page.location ?? "" })),
      })),
      active: next.active ?? null,
      panes: next.panes?.map(({ id, active }) => ({ id, active: active ?? null })),
    };
    const current = {
      tabs: props.tabs.map((tab) => ({
        id: tab.id,
        pane: tab.pane,
        index: tab.index,
        pages: tab.pages,
      })),
      active: props.active,
      panes: props.panes,
    };
    if (JSON.stringify(layout) !== JSON.stringify(current)) {
      for (const tab of layout.tabs) {
        const prior = props.tabs.find((entry) => entry.id === tab.id);
        const page = tab.pages[tab.index];
        if (!prior || !page?.url) continue;
        const pagesChanged = JSON.stringify(prior.pages) !== JSON.stringify(tab.pages);
        const action = pagesChanged
          ? "address"
          : tab.index < prior.index
            ? "back"
            : tab.index > prior.index
              ? "forward"
              : undefined;
        if (action && !blocked(tab.id)) props.onNavigate?.(tab.id, page, action);
      }
      props.onLayout(layout);
    }
  };
  const pane = () => ({
    id: props.panes?.[0]?.id ?? "browser-pane",
    tabs: state().tabs,
    active: props.active,
  });
  const tabBar = () => (
    <BrowserTabBar
      externalBarId={barId}
      pane={pane()}
      panes={[pane()]}
      number={1}
      actions={props.actions}
      appearance={props.tabAppearance}
      onSelectTab={({ tab }) => update({ ...state(), active: tab })}
      onCloseTab={({ tab }) => {
        const tabs = state().tabs?.filter((entry) => entry.id !== tab) ?? [];
        update({
          ...state(),
          tabs,
          active: props.active === tab ? (tabs[0]?.id ?? null) : props.active,
        });
      }}
    />
  );
  return (
    <>
      <If
        when={props.installation}
        else={
          <View class="flex-1 min-h-0">
            <Each of={props.commands ?? []} key={(command) => command.tab}>
              {(command) => (
                <View class="flex-row items-center gap-2">
                  <Text size="sm">
                    {props.tabs.find((tab) => tab.id === command().tab)?.pages.at(-1)?.title ??
                      command().tab}
                  </Text>
                  <Text size="sm">
                    {command().phase === "pending"
                      ? t("browser.actionPending")
                      : command().phase === "uncertain"
                        ? t("devices.uncertain")
                        : (command().error ?? t("browser.actionFailed"))}
                  </Text>
                  <If when={command().phase === "uncertain" && props.onCheckCommand}>
                    <Button
                      testID={`browser-check:${command().tab}`}
                      variant="outline"
                      size="sm"
                      disabled={command().checking}
                      onPress={() => props.onCheckCommand?.(command().tab)}
                    >
                      {t("devices.checkAgain")}
                    </Button>
                  </If>
                </View>
              )}
            </Each>
            <If
              when={
                props.commands?.some((command) => command.phase === "uncertain") &&
                props.onAdoptCurrentTabs
              }
            >
              <Text>
                Review the Node's current tabs. This does not replay the action or establish its
                outcome.
              </Text>
              <Button onPress={() => props.onAdoptCurrentTabs?.()}>Use current Node tabs</Button>
            </If>
            <If when={props.onNew}>
              <View class="flex-row justify-end">
                <Button
                  testID="remote-new-tab"
                  variant="ghost"
                  size="sm"
                  onPress={() => props.onNew?.()}
                >
                  {sharedText("browser.newTab")}
                </Button>
              </View>
            </If>
            {props.renderTabBar?.(tabBar)}
            <Browser
              ref={(ref) => {
                browser = ref;
              }}
              externalBarId={barId}
              hideTabBar={!!props.renderTabBar}
              tabAppearance={props.tabAppearance}
              actions={props.renderTabBar ? undefined : props.actions}
              renderRemoteSurface={props.renderRemoteSurface}
              state={state()}
              onStateChange={({ state }) => update(state)}
              onReload={({ page }) => {
                const tab = owner(page);
                if (tab && !blocked(tab)) props.onReload(tab);
              }}
              onRemoteInput={({ page, input }) => {
                const tab = owner(page);
                if (tab) props.onInput(tab, input);
              }}
              hasCopyRemoteSelection={!!props.onCopy}
              onCopyRemoteSelection={({ page, action, copy }) => {
                const tab = owner(page);
                if (!tab || !props.onCopy || (action !== "copy" && action !== "cut")) return;
                const target = browser;
                void props.onCopy(tab, action).then(
                  (text) => target?.writeCopy(page.id, copy, text),
                  () => target?.writeCopy(page.id, copy),
                );
              }}
              hasTakeOver={!!props.onTakeOver}
              hasAskAgent={!!props.onAskAgent}
              hasRefreshNetwork={!!props.onRefreshNetwork}
              onTakeOver={
                props.onTakeOver
                  ? ({ page }) => {
                      const tab = owner(page);
                      if (tab) props.onTakeOver?.(tab);
                    }
                  : undefined
              }
              onAskAgent={
                props.onAskAgent
                  ? ({ page, message }) => {
                      const tab = owner(page);
                      if (tab) props.onAskAgent?.(tab, message);
                    }
                  : undefined
              }
              onRefreshNetwork={
                props.onRefreshNetwork
                  ? ({ page }) => {
                      const tab = owner(page);
                      if (tab) props.onRefreshNetwork?.(tab);
                    }
                  : undefined
              }
              onWebViewChange={
                props.onViewChange
                  ? ({ page, view }) => {
                      const tab = owner(page);
                      if (tab) props.onViewChange?.(tab, view);
                    }
                  : undefined
              }
            />
          </View>
        }
      >
        <BrowserInstall
          status={props.installation!}
          onInstall={props.onInstall}
          onCheckOutcome={props.onCheckInstall}
        />
      </If>
      <Each of={props.mediaRequest ? [props.mediaRequest] : []} key={(request) => request.id}>
        {(request) => (
          <BrowserMediaPrompt
            request={request()}
            onAnswer={props.onMediaAnswer}
            onPickFile={props.onMediaPickFile}
            onCheck={props.onCheckMedia}
            onDismiss={props.onDismissMedia}
            onAbandon={props.onAbandonMedia}
          />
        )}
      </Each>
    </>
  );
}
