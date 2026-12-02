import type { Remote as StateRemote } from "@bowl42/keywire/state";
import {
  actOnBrowserPage,
  type BrowserInput,
  BrowserState,
  browserCollection,
  browserTabsCollection,
  type Clip,
  copySelection,
  decodeBrowser,
  decodeBrowserTab,
  frameable,
  pasteInputs,
  readClipboard,
} from "@vandra/app";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import {
  type BrowserPage,
  type BrowserRemoteInput,
  type BrowserWebView,
  resolveWebAddress,
  type useBrowser,
} from "@/components/browser";
import { useCollection } from "../node/hooks.ts";
import { copyToDevice, pageOf, type RichPaste, richPaste } from "./deviceClipboard.ts";
import { GetBrowser } from "./GetBrowser.tsx";
import { NotFramed } from "./NotFramed.tsx";
import { type RemoteFeed, RemotePage } from "./RemotePage.tsx";
import { browserInput, followConsole } from "./remoteInput.ts";
import { TouchGestures } from "./remoteTouch.ts";

type Remote = {
  url: string;
  // adopt is the Node's page it shows, opened by another page.
  adopt?: string;
  page: BrowserPage;
  tab?: string;
  // dark is the scheme last asked of the Node's page.
  dark?: boolean;
  // console says its console is open here, so followed there.
  console?: boolean;
  touch: TouchGestures;
  // agent says this conversation's agent opened it; at is when it last
  // acted in it, or opened it.
  agent?: boolean;
  at: number;
  // session is the conversation whose panel it is in.
  session: string | undefined;
  // size is the room it was last given, said again each time its view
  // opens: the page lays out at it.
  size?: BrowserInput | undefined;
  send?: ((input: BrowserInput) => void) | undefined;
  feed: RemoteFeed;
};

let remotes = 0;

// useRemotePages shows web pages through the Node's browser where it has
// one: what reaches the Node's machine opens, its local addresses too.
// Elsewhere they stay as they are, in a frame.
export function useRemotePages(
  client: StateRemote,
  browser: ReturnType<typeof useBrowser>,
  session: string | undefined,
  // reveal opens the panel, for a page opened from a page shown here.
  reveal: () => void,
  // visible says the panel shows: pages stream only while it does.
  visible: boolean,
  // everywhere are the pages open in any conversation's panel: the others
  // are closed.
  everywhere: Set<string>,
) {
  const row = useCollection(client, browserCollection)?.[0];
  // Where it cannot run one, pages stay in frames; elsewhere the Node is
  // asked to open them, and looks for a browser as it is.
  const unsupported =
    row !== undefined && decodeBrowser(row.data).state === BrowserState.UNSUPPORTED;
  const pages = useRef(new Map<string, Remote>());
  // hidden says the small window was closed, until the agent opens another
  // page; pipShown is the page it shows.
  const [hidden, setHidden] = useState(false);
  const [pipShown, setPipShown] = useState<string>();
  const latest = useRef(browser.update);
  latest.current = browser.update;

  // toRemote is page, shown through the Node's browser if it may be.
  const toRemote = (page: BrowserPage): BrowserPage => {
    if (page.content.type !== "web" || page.content.remote) return page;
    if (unsupported) return framed(page);
    return remotePage(page, `remote-${++remotes}`);
  };

  // offer is page under id, for a Node with no browser: the choice of
  // getting one, which becomes the page once there.
  const offer = (page: BrowserPage, id: string): BrowserPage => {
    if (page.content.type !== "web") return page;
    const url = page.content.url;
    const element = (
      <GetBrowser
        client={client}
        url={url}
        ready={() => latest.current(remotePage(page, id))}
        frame={() => latest.current(framed({ ...page, id }))}
      />
    );
    return { ...page, id, content: { type: "custom", element } };
  };

  // framed is page in a frame, which becomes a way to open it elsewhere if
  // its site says it may not be framed.
  const framed = (page: BrowserPage): BrowserPage => {
    if (page.content.type !== "web") return page;
    const url = page.content.url;
    frameable(client, url).then(
      (ok) => {
        if (!ok)
          latest.current({
            ...page,
            content: { type: "custom", element: <NotFramed url={url} /> },
          });
      },
      () => {},
    );
    return page;
  };

  // remotePage is page as the Node's browser shows it, under id; adopt
  // is a page there already, opened by another.
  const remotePage = (
    page: BrowserPage,
    id: string,
    adopt?: string,
    byAgent?: boolean,
  ): BrowserPage => {
    if (page.content.type !== "web") return page;
    const url = page.content.url;
    const shown: BrowserPage = { ...page, id, content: { type: "web", url, remote: {} } };
    const r: Remote = {
      url,
      ...(adopt ? { adopt, tab: adopt } : {}),
      ...(byAgent ? { agent: true } : {}),
      at: Date.now(),
      session,
      page: shown,
      touch: new TouchGestures(),
      feed: {
        show: ({ remote, agent, console, error }) => {
          const was = r.page.content.type === "web" ? r.page.content.agent?.action : undefined;
          if (agent && agent.action !== was) r.at = Date.now();
          r.page = {
            ...r.page,
            content: {
              type: "web",
              url: r.url,
              remote,
              ...(agent ? { agent } : {}),
              ...(console ? { console } : {}),
              ...(error ? { error } : {}),
            },
          };
          latest.current(r.page);
        },
        opened: (tab) => {
          r.tab = tab.id;
        },
        // No browser yet: the offer of one; a Node that runs none, a frame.
        refused: (missing) => {
          pages.current.delete(id);
          latest.current(missing ? offer(page, id) : framed({ ...page, id }));
        },
        input: (send) => {
          r.send = send;
          if (r.size) send?.(r.size);
          if (r.console) send?.(followConsole(true));
        },
      },
    };
    pages.current.set(id, r);
    return shown;
  };

  // Where a link in the page leads, its tab and address say; a page it
  // opened in a new window opens beside it.
  const tabRows = useCollection(client, browserTabsCollection);
  const openPage = useRef((page: BrowserPage, show: boolean) => {
    browser.open(page);
    if (show) reveal();
  });
  openPage.current = (page, show) => {
    browser.open(page);
    if (show) reveal();
  };
  // seen are the Node's pages offered here once, not again once closed.
  const seen = useRef(new Set<string>());
  const asRemote = useRef(remotePage);
  asRemote.current = remotePage;
  useEffect(() => {
    const known = new Set([...pages.current.values()].map((r) => r.tab));
    const here = new Set(
      [...pages.current.values()].filter((r) => r.session === session).map((r) => r.tab),
    );
    for (const row of tabRows ?? []) {
      const tab = decodeBrowserTab(row.data);
      // A page this conversation's agent opened, or one opened from a page
      // of its panel, opens beside it; the panel opens for the latter only,
      // as the agent's work does not take the screen. Another's waits for
      // it to be shown.
      const fromPage = !!tab.opener && here.has(tab.opener);
      const ours = fromPage || (session && tab.session === session);
      if (ours && !known.has(tab.id) && !seen.current.has(tab.id)) {
        seen.current.add(tab.id);
        known.add(tab.id);
        const page = resolveWebAddress(tab.url) ?? {
          id: tab.id,
          title: tab.url,
          content: { type: "web" as const, url: tab.url },
        };
        openPage.current(
          asRemote.current(
            { ...page, title: tab.title || page.title },
            `remote-${++remotes}`,
            tab.id,
            !fromPage,
          ),
          fromPage,
        );
        // A new page of the agent's shows again what was hidden.
        if (!fromPage) setHidden(false);
      }
      for (const r of pages.current.values()) {
        if (r.tab !== tab.id) continue;
        const title = tab.title || r.page.title;
        if (r.page.title === title && r.page.location === tab.url) continue;
        r.page = { ...r.page, title, location: tab.url };
        latest.current(r.page);
      }
    }
  }, [tabRows, session]);

  // A conversation shown again shows its pages as they are now: they
  // changed unseen, as only the one shown is updated.
  useEffect(() => {
    for (const r of pages.current.values()) if (r.session === session) latest.current(r.page);
  }, [session]);

  const state = browser.state;
  const open = new Set(state.tabs.flatMap((t) => t.pages.map((p) => p.id)));
  const activeTabs = new Set(state.panes ? state.panes.map((p) => p.active) : [state.active]);
  const shown = new Set(
    visible ? state.tabs.filter((t) => activeTabs.has(t.id)).map((t) => t.pages[t.index]?.id) : [],
  );
  // The agent's pages, while the panel is closed, show in a small window:
  // the one it shows streams.
  const agentPages = [...pages.current]
    .filter(([id, r]) => r.agent && open.has(id))
    .map(([id, r]) => ({ id, remote: r }));
  const small = !visible && !hidden && agentPages.length > 0;
  const active = small
    ? agentPages.reduce((a, b) => (b.remote.at > a.remote.at ? b : a)).id
    : undefined;
  // Until it says which it shows, it shows the one the agent is on.
  const showing = agentPages.some((p) => p.id === pipShown) ? pipShown : active;
  if (small && showing) shown.add(showing);
  // Pages closed in the panel are forgotten, their Node's page with them:
  // RemotePage closes its own as it goes, and an adopted one is closed here,
  // as only the panel closes it.
  for (const [id, r] of pages.current) {
    if (everywhere.has(id)) continue;
    pages.current.delete(id);
    if (r.adopt)
      void actOnBrowserPage(client, r.adopt, { case: "close", value: true }).catch(() => {});
  }

  const feeds: ReactNode = [...pages.current].map(([id, r]) => (
    <RemotePage
      key={id}
      client={client}
      url={r.url}
      adopt={r.adopt}
      shown={shown.has(id)}
      feed={r.feed}
    />
  ));

  // A paste's formats beyond its text, which the page's panel does not
  // read: taken from the event, for the page whose panel it is in, before
  // that panel sends its text in it.
  const rich = useRef<{ page: Remote; extra: RichPaste }>(undefined);
  useEffect(() => {
    const capture = (event: ClipboardEvent) => {
      const target = event.target;
      if (!(target instanceof Element) || !event.clipboardData) return;
      if (!target.closest('[data-slot="browser-remote-input"]')) return;
      // Another hook's pages are its own.
      const page = pageOf(target, pages.current.values(), (r) =>
        r.page.content.type === "web" ? r.page.content.remote?.frame : undefined,
      );
      const extra = page && richPaste(event.clipboardData);
      if (!page || !extra) return;
      const text = event.clipboardData.getData("text/plain");
      const stash = { page, extra };
      rich.current = stash;
      // An image alone the panel does not send: it goes from here.
      setTimeout(() => {
        if (rich.current !== stash) return;
        rich.current = undefined;
        if (!text) void paste(page, { text: "" }, extra);
      });
    };
    window.addEventListener("paste", capture, true);
    return () => window.removeEventListener("paste", capture, true);
  }, []);

  const handlers = useMemo(
    () => ({
      onRemoteInput: (page: BrowserPage, input: BrowserRemoteInput) => {
        const r = pages.current.get(page.id);
        if (!r) return;
        for (const each of r.touch.take(input)) {
          if (each.type === "paste") {
            const stash = rich.current;
            rich.current = undefined;
            void paste(r, { text: each.text }, stash?.page === r ? stash.extra : undefined);
            continue;
          }
          const m = browserInput(each);
          if (m?.kind.case === "resize") r.size = m;
          if (m) r.send?.(m);
        }
      },
      onWebViewChange: (page: BrowserPage, view: BrowserWebView) => {
        const r = pages.current.get(page.id);
        if (!r) return;
        if (r.console !== view.console) {
          r.console = view.console;
          r.send?.(followConsole(view.console));
        }
        if (!r.tab || r.dark === view.dark) return;
        r.dark = view.dark;
        void actOnBrowserPage(client, r.tab, { case: "dark", value: view.dark }).catch(() => {});
      },
      // A copy goes on the clipboard here, its text within the gesture and
      // its richer formats after; the panel writes only text answered.
      copyRemoteSelection: (page: BrowserPage) => {
        const tab = pages.current.get(page.id)?.tab;
        if (!tab) return Promise.resolve(undefined);
        // Written within the gesture that asked: no await before.
        return copyToDevice(
          copySelection(client, tab).catch(() => undefined),
          (c) => readClipboard(client, tab, c),
        );
      },
      onReload: (page: BrowserPage) => {
        const tab = pages.current.get(page.id)?.tab;
        if (tab)
          void actOnBrowserPage(client, tab, { case: "reload", value: true }).catch(() => {});
      },
    }),
    [client],
  );
  const pip: SmallWindow | undefined =
    small && active
      ? {
          pages: agentPages.map(({ id, remote }) => ({ id, page: remote.page })),
          active,
          onShownChange: setPipShown,
          onExpand: (id) => {
            const r = pages.current.get(id);
            if (r) openPage.current(r.page, true);
          },
          onClose: () => setHidden(true),
        }
      : undefined;
  return { toRemote, feeds, pip, ...handlers };
}

// SmallWindow is the agent's pages as the small window shows them.
export type SmallWindow = {
  pages: { id: string; page: BrowserPage }[];
  // active is the one the agent acted in last.
  active: string;
  onShownChange: (id: string) => void;
  onExpand: (id: string) => void;
  onClose: () => void;
};

// paste sends clip, with what else the paste carried, to the page of r.
async function paste(
  r: { send?: ((input: BrowserInput) => void) | undefined },
  clip: Clip,
  extra?: RichPaste,
) {
  const png = extra?.png ? new Uint8Array(await extra.png.arrayBuffer()) : undefined;
  for (const m of pasteInputs({
    ...clip,
    ...(extra?.html ? { html: extra.html } : {}),
    ...(png ? { png } : {}),
  }))
    r.send?.(m);
}
