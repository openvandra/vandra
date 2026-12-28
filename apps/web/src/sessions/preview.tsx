import { Folder01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { type PathEntry, PathKind, readPath, scopedId } from "@vandra/app";
import {
  type ComponentProps,
  createContext,
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  AgentAppPanelClose,
  AgentAppPanelExpand,
  AgentAppPanels,
  type AgentAppPanelsLabels,
  useAgentAppPanelBar,
} from "@/components/agent-app/agent-app";
import {
  Browser,
  type BrowserLabels,
  type BrowserPage,
  type BrowserState,
  resolveWebAddress,
  useBrowser,
} from "@/components/browser";
import { PictureInPicture } from "@/components/picture-in-picture";
import { toast } from "@/components/ui/toast";
import { useTouchFirst } from "@/hooks/use-touch-first";
import { formatNumber, formatPercent } from "../shared/format.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { showLocalPath } from "../shared/shell.ts";
import { useMessageLocale } from "../shared/useMessages.ts";
import { browserLabels } from "./browserLabels.ts";
import { fileGlyph } from "./fileGlyph.ts";
import { fileViewerLabels, tableViewerLabels } from "./fileViewerLabels.ts";
import { normalizeNodePath } from "./localLinkPath.ts";
import { relative } from "./PastSessions.tsx";
import { pagesCallout } from "./pagesCallout.ts";
import { kept, type Visit, visited } from "./panels.ts";
import {
  buildPreviewPage,
  downloadNodeFile,
  downloadNodePath,
  ObjectUrlPool,
  pageBlobUrls,
} from "./pathOpen.ts";
import { closePanelTab, useTerminalStart } from "./terminalPage.tsx";
import { type SmallWindow, useRemotePages } from "./useRemotePages.tsx";
import { codeViewerLabels, viewerLabels } from "./viewerLabels.ts";

// show opens a page in the panel beside the conversation, and the panel.
type Show = (page: BrowserPage) => void;

const ShowContext = createContext<Show | undefined>(undefined);

// useShow is how a part of the conversation opens something beside it;
// undefined where there is no panel.
export const useShow = () => useContext(ShowContext);

// NodePathActions opens or downloads a path on the selected Node; undefined
// where the viewer may not read the Node's files (e.g. a shared guest view
// or a temporarily paired device).
export interface NodePathActions {
  open(path: string, opts?: { inPlace?: boolean }): Promise<void>;
  download(path: string): Promise<void>;
  inspect(path: string): Promise<PathKind | undefined>;
  canReveal: boolean;
}

const NodePathContext = createContext<NodePathActions | undefined>(undefined);

export const useNodePath = () => useContext(NodePathContext);

// Update changes a page wherever it is open, as what it shows changes.
type Update = (page: BrowserPage) => void;

const UpdateContext = createContext<Update | undefined>(undefined);

export const useUpdatePage = () => useContext(UpdateContext);

// webPage is a web address as a page, if it is one the panel may show.
export function webPage(href: string, base = location.href): BrowserPage | undefined {
  let url: URL;
  try {
    url = new URL(href, base);
  } catch {
    return undefined;
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") return undefined;
  // A page of Vandra's own origin could reach the app from the frame.
  if (url.origin === new URL(base).origin) return undefined;
  return {
    id: url.href,
    title: url.host,
    location: url.href,
    content: { type: "web", url: url.href },
  };
}

// Places sets the places a conversation has to open in its panel, from
// its start page; undefined while it has none.
type Places = (places: BrowserPage[] | undefined) => void;

const PlacesContext = createContext<Places | undefined>(undefined);

// usePanelPlaces offers places, kept the same while they are, on the
// panel's start page while the conversation shows.
export function usePanelPlaces(places: BrowserPage[]) {
  const set = useContext(PlacesContext);
  useEffect(() => {
    set?.(places);
    return () => set?.(undefined);
  }, [set, places]);
}

const OpenContext = createContext<ReadonlySet<string>>(new Set());

// useOpenPages are the ids of the pages the conversation's panel shows in
// its tabs, for a page to follow what it shows only while it shows.
export const useOpenPages = () => useContext(OpenContext);

type Start = NonNullable<ComponentProps<typeof Browser>["start"]>;

// Panel is a conversation's pages, whether its panel shows, and the pages
// it showed last.
type Panel = { state: BrowserState; open: boolean; visits: Visit<BrowserPage>[] };
type Panels = Map<string, Panel>;

const noPanel: Panel = { state: { tabs: [], active: null }, open: false, visits: [] };

// maxVisits bounds the recent pages of a conversation's start page.
const maxVisits = 8;

// shownPages are the pages its tabs show, but a new tab's.
const shownPages = (state: BrowserState) =>
  state.tabs.flatMap((tab) => {
    const page = tab.pages[tab.index];
    return page && page.content.type !== "start" ? [page] : [];
  });

// maxKept bounds the conversations whose pages are kept: those of one
// shown before them close.
const maxKept = 16;

// PreviewPanels is the main area with a browser beside it, for what the
// agent links to, its output and its changes; web pages through client's
// browser where its Node has one.
export function PreviewPanels({
  client,
  nodeKey,
  session,
  allowTerminal,
  liveAgentTerminal = false,
  allowNodePath = true,
  onNodeMachine,
  children,
}: {
  client: Remote;
  nodeKey: string;
  // session is the conversation shown, whose agent's pages open here.
  session?: string | undefined;
  allowTerminal: boolean;
  // liveAgentTerminal says the session's agent plugin hosts a live terminal.
  liveAgentTerminal?: boolean;
  // allowNodePath is false for temporarily paired devices that may not read
  // Node paths via file.read / file/.
  allowNodePath?: boolean;
  // onNodeMachine says this device is client's Node's own machine.
  onNodeMachine: boolean;
  children: ReactNode;
}) {
  // Each conversation has its own pages, as it left them: kept for those
  // shown last, so their Node's pages stay open meanwhile.
  const [panels, setKept] = useState<Panels>(() => new Map());
  const key = scopedId(nodeKey, session ?? "");
  const here = panels.get(key) ?? noPanel;
  const keep = useCallback(
    (change: (p: Panel) => Panel) => setKept((all) => kept(all, key, noPanel, change, maxKept)),
    [key],
  );
  const browser = useBrowser({
    value: here.state,
    onValueChange: (state) =>
      keep((p) => ({
        ...p,
        state,
        visits: visited(p.visits, shownPages(p.state), shownPages(state), Date.now(), maxVisits),
      })),
  });
  const [places, setPlaces] = useState<BrowserPage[]>();
  const locale = useMessageLocale();
  // While the panel is closed, no page shows.
  const openIds = useMemo(
    () => new Set(here.open ? here.state.tabs.map((tab) => tab.pages[tab.index]?.id ?? "") : []),
    [here.state, here.open],
  );
  const startVisible =
    here.open &&
    (!here.state.tabs.length ||
      here.state.tabs.some((tab) => tab.pages[tab.index]?.content.type === "start"));
  const terminal = useTerminalStart(
    client,
    allowTerminal && startVisible ? session : undefined,
    browser,
    liveAgentTerminal,
  );
  const start = useMemo<Start>(() => {
    const suggested = [...(places ?? []), ...terminal.pages.filter((p) => !openIds.has(p.id))];
    const placed = new Set(suggested.map((p) => p.id));
    return {
      actions: terminal.actions,
      suggested: suggested.map((page) => ({ page })),
      recent: here.visits
        .filter(
          (v) =>
            !v.page.id.startsWith("terminal:") &&
            !v.page.id.startsWith("agent-terminal:") &&
            !openIds.has(v.page.id) &&
            !placed.has(v.page.id),
        )
        .map((v) => ({
          page: v.page,
          ...(v.page.location ? { description: v.page.location } : {}),
          time: relative(v.at, Date.now(), locale),
        })),
    };
  }, [places, terminal, here.visits, openIds, locale]);
  const masked = useMasking();
  const open = !masked && here.open;
  const setOpen = useCallback((open: boolean) => keep((p) => ({ ...p, open })), [keep]);
  const everywhere = useMemo(
    () =>
      new Set(
        [...panels.values()].flatMap((p) =>
          p.state.tabs.flatMap((t) => t.pages.map((pg) => pg.id)),
        ),
      ),
    [panels],
  );
  const remote = useRemotePages(
    client,
    browser,
    session,
    () => setOpen(true),
    open,
    everywhere,
    onNodeMachine,
  );
  // On a touch-first screen, the agent's pages are a count on the panel's
  // button, and it opens at the one the agent acted in last, as the small
  // window's expand does.
  const touchFirst = useTouchFirst();
  const pip = masked ? undefined : remote.pip;
  const callout = pagesCallout(
    touchFirst,
    pip?.pages.map(({ page }) => asks(page)),
  );
  const counted = callout?.kind === "count" ? callout.count : 0;
  const attention = callout?.kind === "count" && callout.attention;
  const count = useMemo(
    () => (counted > 0 ? { count: counted, attention } : undefined),
    [counted, attention],
  );
  // Only the page shown streams, and only it is heard asking: with no
  // window to choose one in, it is the one the agent acted in last.
  const follow = pip?.onShownChange;
  const active = count ? pip?.active : undefined;
  useEffect(() => {
    if (active) follow?.(active);
  }, [active, follow]);
  const openPanel = useCallback(
    (open: boolean) => (open && count && pip ? pip.onExpand(pip.active) : setOpen(open)),
    [count, pip, setOpen],
  );
  // Stable, for effects that update a page to depend on.
  const latest = useRef(browser.update);
  latest.current = browser.update;
  const update = useCallback<Update>((page) => latest.current(page), []);
  const toRemote = useRef(remote.toRemote);
  toRemote.current = remote.toRemote;
  const show = useMemo<Show>(
    () => (page) => {
      browser.open(toRemote.current(page));
      setOpen(true);
    },
    [browser.open, setOpen],
  );
  // Kept panels outlive the selected Node's client.
  const [urls] = useState(() => new ObjectUrlPool());
  useEffect(() => () => urls.clear(), [urls]);
  useEffect(() => {
    const referenced = new Set<string>();
    for (const panel of panels.values()) {
      for (const tab of panel.state.tabs) {
        for (const page of tab.pages) {
          for (const url of pageBlobUrls(page)) referenced.add(url);
        }
      }
      for (const visit of panel.visits) {
        for (const url of pageBlobUrls(visit.page)) referenced.add(url);
      }
    }
    urls.retain(referenced);
  }, [panels, urls]);

  const scopeAbort = useRef<AbortController | null>(null);
  useLayoutEffect(() => {
    void client;
    void session;
    const controller = new AbortController();
    scopeAbort.current = controller;
    return () => controller.abort();
  }, [client, session]);

  const iconForEntry = useCallback((entry: PathEntry) => {
    const glyph = entry.kind === PathKind.DIRECTORY ? Folder01Icon : fileGlyph(entry.name, "");
    return <HugeiconsIcon icon={glyph} strokeWidth={2} />;
  }, []);

  const parentIcon = useMemo(() => <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />, []);

  const { navigate } = browser;
  const openPath = useCallback(
    async (rawPath: string, opts?: { inPlace?: boolean }) => {
      const path = normalizeNodePath(rawPath);
      const signal = scopeAbort.current?.signal;
      if (!signal || signal.aborted) return;
      try {
        const info = await readPath(client, path);
        if (signal.aborted) return;
        const page = await buildPreviewPage(client, info, urls, {
          iconForEntry,
          parentIcon,
          partialLabel: (n) => t("session.pathDirPartial", { n }),
          signal,
        });
        if (signal.aborted) {
          if (page) {
            for (const url of pageBlobUrls(page)) urls.revoke(url);
          }
          return;
        }
        if (page) {
          if (opts?.inPlace) {
            navigate(page);
            setOpen(true);
          } else {
            update(page);
            show(page);
          }
          return;
        }
        if (onNodeMachine) {
          await showLocalPath(path);
        } else {
          await downloadNodeFile(client, info);
        }
      } catch (e: unknown) {
        if (signal.aborted) return;
        toast.add({
          title: t("session.openPathFailed"),
          description: privateText(e instanceof Error ? e.message : String(e)),
        });
      }
    },
    [client, urls, iconForEntry, parentIcon, navigate, setOpen, update, show, onNodeMachine],
  );

  const downloadPath = useCallback(
    async (rawPath: string) => {
      try {
        await downloadNodePath(client, normalizeNodePath(rawPath));
      } catch (e: unknown) {
        toast.add({
          title: t("session.downloadPathFailed"),
          description: privateText(e instanceof Error ? e.message : String(e)),
        });
      }
    },
    [client],
  );

  const inspectPath = useCallback(
    async (rawPath: string): Promise<PathKind | undefined> => {
      try {
        const info = await readPath(client, normalizeNodePath(rawPath));
        return info.kind;
      } catch {
        return undefined;
      }
    },
    [client],
  );

  const nodePath = useMemo<NodePathActions | undefined>(
    () =>
      allowNodePath
        ? {
            open: openPath,
            download: downloadPath,
            inspect: inspectPath,
            canReveal: onNodeMachine,
          }
        : undefined,
    [allowNodePath, openPath, downloadPath, inspectPath, onNodeMachine],
  );

  return (
    <ShowContext value={show}>
      <NodePathContext value={nodePath}>
        <UpdateContext value={update}>
          <PlacesContext value={setPlaces}>
            <OpenContext value={openIds}>
              {remote.feeds}
              <AgentAppPanels
                title={t("preview.title")}
                bar={false}
                open={open}
                onOpenChange={openPanel}
                {...(count ? { count } : {})}
                labels={
                  {
                    close: t("preview.close"),
                    resize: t("preview.title"),
                    expand: t("preview.expand"),
                    collapse: t("preview.collapse"),
                  } satisfies AgentAppPanelsLabels
                }
                panel={
                  masked ? (
                    "***"
                  ) : (
                    <PreviewBrowser
                      browser={{ ...browser, close: (id) => closePanelTab(browser, id) }}
                      start={start}
                      resolveAddress={(address) => {
                        const page = resolveWebAddress(address);
                        return page && remote.toRemote(page);
                      }}
                      onOpenFile={(file, { newTab }) =>
                        void openPath(file.path, { inPlace: !newTab })
                      }
                      onRemoteInput={remote.onRemoteInput}
                      onReload={remote.onReload}
                      onWebViewChange={remote.onWebViewChange}
                      copyRemoteSelection={remote.copyRemoteSelection}
                    />
                  )
                }
              >
                <div className="relative flex min-h-0 flex-1 flex-col">
                  {children}
                  <AgentPages pip={callout?.kind === "window" ? pip : undefined} />
                </div>
              </AgentAppPanels>
            </OpenContext>
          </PlacesContext>
        </UpdateContext>
      </NodePathContext>
    </ShowContext>
  );
}

// PreviewBrowser puts its bar in the titlebar's row, where there is one.
function PreviewBrowser({
  browser,
  ...props
}: { browser: ReturnType<typeof useBrowser> } & Pick<
  ComponentProps<typeof Browser>,
  | "resolveAddress"
  | "onOpenFile"
  | "onRemoteInput"
  | "onReload"
  | "onWebViewChange"
  | "copyRemoteSelection"
  | "start"
>) {
  return (
    <Browser
      browser={browser}
      barContainer={useAgentAppPanelBar()}
      actions={
        <>
          <AgentAppPanelExpand />
          <AgentAppPanelClose />
        </>
      }
      labels={
        {
          ...browserLabels(),
          viewers: {
            ...viewerLabels(),
            code: {
              wrap: t("markdown.wrap"),
              lines: (n) => t(n === 1 ? "markdown.line" : "markdown.lines", { n }),
              files: (n) => t(n === 1 ? "turn.oneFile" : "turn.files", { n }),
              changes: (added, removed) => `+${formatNumber(added)} −${formatNumber(removed)}`,
              viewer: codeViewerLabels(),
            },
            files: fileViewerLabels(),
            table: tableViewerLabels(),
            media: {
              comparison: { position: (position) => formatPercent(position / 100) },
            },
          },
        } satisfies Partial<BrowserLabels>
      }
      {...props}
    />
  );
}

// AgentPages shows the agent's pages in a small window in a corner, while
// the panel is closed: the one it acts in, a page's own question called out.
// Once shown, it stays rendered with what it last showed, to go out as it
// came.
function AgentPages({ pip: now }: { pip: SmallWindow | undefined }) {
  const last = useRef(now);
  if (now) last.current = now;
  const pip = last.current;
  if (!pip) return null;
  return (
    <PictureInPicture
      open={now !== undefined}
      items={pip.pages.map(({ id, page }) => {
        const remote = page.content.type === "web" ? page.content.remote : undefined;
        const frame = remote?.frame;
        const preview = frame?.canvas ? (
          <CanvasCopy key={id} source={frame.canvas} />
        ) : frame?.src ? (
          <img
            key={id}
            src={frame.src}
            alt=""
            draggable={false}
            className="size-full object-cover object-top"
          />
        ) : undefined;
        return {
          id,
          title: page.title,
          // It opens as a pill, a card only once the reader asks.
          form: "pill" as const,
          ...(preview ? { preview } : {}),
          ...(asks(page) ? { attention: t("pip.asks") } : {}),
        };
      })}
      active={pip.active}
      onShownChange={pip.onShownChange}
      onExpand={pip.onExpand}
      onClose={pip.onClose}
      labels={{
        expand: t("pip.expand"),
        close: t("pip.close"),
        minimize: t("pip.minimize"),
        restore: t("pip.restore"),
        follow: t("pip.follow"),
        untuck: t("pip.untuck"),
        item: (n, count, title) => t("pip.item", { n, count, title }),
        keys: (many) => t(many ? "pip.keysMany" : "pip.keys"),
      }}
    />
  );
}

// asks is whether a page asks the reader: a dialog, or a select open.
function asks(page: BrowserPage): boolean {
  const remote = page.content.type === "web" ? page.content.remote : undefined;
  return Boolean(remote?.dialog || remote?.select);
}

// CanvasCopy draws a page's video, which shows on its own canvas in the
// panel, in a canvas of its own, a frame at a time.
function CanvasCopy({ source }: { source: HTMLCanvasElement }) {
  const ref = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    let frame = requestAnimationFrame(function draw() {
      const c = ref.current;
      if (c && source.width && source.height) {
        const w = Math.max(1, Math.round(c.clientWidth * devicePixelRatio));
        const h = Math.round((w * source.height) / source.width);
        if (c.width !== w || c.height !== h) {
          c.width = w;
          c.height = h;
        }
        c.getContext("2d")?.drawImage(source, 0, 0, w, h);
      }
      frame = requestAnimationFrame(draw);
    });
    return () => cancelAnimationFrame(frame);
  }, [source]);
  return <canvas ref={ref} className="size-full object-cover object-top" />;
}
