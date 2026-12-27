import { create, toBinary } from "@bufbuild/protobuf";
import { Failure, type Mirror, type Remote, Uncertain } from "@openvandra/keywire/state";
import {
  actOnBrowserPage,
  type Browser,
  type BrowserInput,
  BrowserInputSchema,
  type BrowserMedia,
  BrowserMediaSource,
  BrowserQuality,
  type BrowserTab,
  browserTabsCollection,
  checkBrowser,
  copySelection,
  decodeBrowserTab,
  downloadBrowser,
  openBrowserPage,
  type PageView,
  viewBrowserPage,
} from "@vandra/app";
import type { BrowserRemote } from "agentui/native";
import type { RemoteBrowserLayout, RemoteBrowserTab } from "../views/RemoteBrowser.tsx";
import { encodeFile } from "./base64.ts";
import { accessLost, nodeAccessLost } from "./settings-mirrors.ts";
import {
  CancelledError,
  COMMAND_TIMEOUT_MS,
  commandWithin,
  READ_TIMEOUT_MS,
  readWithin,
  withinControl,
  withSignal,
} from "./timeout.ts";

const MAX_TABS = 16;
const MAX_VIEWS = 4;
export type BrowserSnapshot = {
  tabs: RemoteBrowserTab[];
  active: string | null;
  panes?: { id: string; active: string | null }[];
  error: string;
  uncertain?: string[];
  installation?: Browser;
  installing?: boolean;
  installUnknown?: boolean;
  media?: { tab: string; request: BrowserMedia; submitted?: boolean };
};
export class NativeBrowser {
  snapshot: BrowserSnapshot = { tabs: [], active: null, error: "" };
  #remote?: Remote;
  #mirror?: Mirror;
  #accessTimer?: ReturnType<typeof setInterval>;
  #generation = 0;
  #visible = false;
  #installation?: AbortController;
  #quality = BrowserQuality.AUTO;
  #draft = 0;
  #opening = 0;
  #rows = new Map<string, BrowserTab>();
  #nodeIds = new Map<string, string>();
  #busy = new Set<string>();
  #uncertain = new Set<string>();
  #feeds = new Map<string, { view?: PageView; sending: number }>();
  #listeners = new Set<(snapshot: BrowserSnapshot) => void>();
  watch(fn: (snapshot: BrowserSnapshot) => void) {
    this.#listeners.add(fn);
    fn(this.snapshot);
    return () => {
      this.#listeners.delete(fn);
    };
  }
  #update(change: Partial<BrowserSnapshot>) {
    this.snapshot = { ...this.snapshot, ...change };
    for (const fn of this.#listeners) fn(this.snapshot);
  }
  attach(remote?: Remote) {
    this.#generation++;
    this.#installation?.abort();
    this.#installation = undefined;
    this.#opening = 0;
    this.#mediaSendingGen = undefined;
    this.#unsubscribe();
    this.#endViews();
    this.#remote = remote;
    this.#rows.clear();
    this.#nodeIds.clear();
    this.#busy.clear();
    this.#uncertain.clear();
    this.#update({
      tabs: [],
      active: null,
      panes: undefined,
      error: "",
      uncertain: [],
      installation: undefined,
      installing: false,
      installUnknown: false,
      media: undefined,
    });
    if (remote && this.#visible) this.#subscribe();
  }
  #sync() {
    if (this.#checkAccess()) return;
    this.#rows = new Map(
      Array.from(this.#mirror?.rows() ?? [], (row) => {
        const tab = decodeBrowserTab(row.data);
        return [tab.id, tab] as const;
      }).slice(0, MAX_TABS),
    );
    const answers = this.#remote && this.#mediaAnswers.get(this.#remote);
    if (answers && this.#mirror?.synced)
      for (const tab of answers.keys()) if (!this.#rows.has(tab)) answers.delete(tab);
    for (const [id, node] of this.#nodeIds) {
      if (
        !this.#rows.has(node) &&
        this.snapshot.tabs.find((t) => t.id === id)?.pages.some((p) => !!p.url)
      ) {
        this.#nodeIds.delete(id);
        this.#busy.delete(id);
        this.snapshot = { ...this.snapshot, tabs: this.snapshot.tabs.filter((t) => t.id !== id) };
      }
    }
    const tabs: RemoteBrowserTab[] = [];
    for (const row of this.#rows.values()) {
      const id = Array.from(this.#nodeIds).find(([, node]) => node === row.id)?.[0] ?? row.id;
      const prior = this.snapshot.tabs.find((t) => t.id === id);
      if (
        !prior &&
        Array.from(this.#busy).some((key) => key.startsWith("draft:") && !this.#nodeIds.has(key))
      )
        continue;
      const page = { title: row.title || row.url, url: row.url };
      tabs.push({
        id,
        pane: prior?.pane,
        pages: [...(row.canBack ? [page] : []), page, ...(row.canForward ? [page] : [])],
        index: row.canBack ? 1 : 0,
        remote: prior?.remote,
        running: !!prior?.remote,
        error: row.error,
        console: prior?.console ?? [],
      });
    }
    tabs.push(
      ...this.snapshot.tabs
        .filter((t) => t.id.startsWith("draft:") && !this.#nodeIds.has(t.id))
        .slice(0, MAX_TABS - tabs.length),
    );
    this.#update({
      tabs,
      active: tabs.some((t) => t.id === this.snapshot.active)
        ? this.snapshot.active
        : (tabs[0]?.id ?? null),
    });
    this.#views();
  }
  #subscribe() {
    if (!this.#remote || this.#mirror) return;
    let mirror: Mirror | undefined;
    let notified = false;
    mirror = this.#remote.mirror(browserTabsCollection, () => {
      if (!mirror) notified = true;
      else if (this.#mirror === mirror) this.#sync();
    });
    this.#mirror = mirror;
    // A synced mirror can terminate without sending another change.
    this.#accessTimer = setInterval(() => this.#checkAccess(), 100);
    if (notified || mirror.error) this.#sync();
  }
  #unsubscribe() {
    clearInterval(this.#accessTimer);
    this.#accessTimer = undefined;
    const mirror = this.#mirror;
    this.#mirror = undefined;
    mirror?.close();
  }
  #checkAccess() {
    const error = this.#mirror?.error;
    if (!accessLost(error)) return false;
    if (nodeAccessLost(error)) this.attach();
    else {
      this.#unsubscribe();
      this.#endViews();
      this.#rows.clear();
      this.#nodeIds.clear();
      this.#update({ tabs: [], active: null, panes: undefined, media: undefined });
    }
    this.#update({ error: String(error) });
    return true;
  }
  select(visible: boolean) {
    this.#visible = visible;
    if (visible) this.#subscribe();
    else this.#unsubscribe();
    this.#views();
  }
  quality(value: BrowserQuality) {
    if (value === this.#quality) return;
    this.#quality = value;
    for (const id of this.#feeds.keys())
      void this.input(id, create(BrowserInputSchema, { kind: { case: "quality", value } }));
  }
  newTab() {
    if (this.snapshot.tabs.length >= MAX_TABS) {
      this.#update({ error: "Close a browser tab first." });
      return;
    }
    const id = `draft:${++this.#draft}`;
    const pane =
      this.snapshot.tabs.find((t) => t.id === this.snapshot.active)?.pane ??
      this.snapshot.panes?.[0]?.id;
    this.#update({
      tabs: [...this.snapshot.tabs, { id, pane, pages: [{ title: "New tab", url: "" }], index: 0 }],
      active: id,
      panes: this.snapshot.panes?.map((p) => (p.id === pane ? { ...p, active: id } : p)),
    });
  }
  layout(layout: RemoteBrowserLayout) {
    const ids = new Set(layout.tabs.map((t) => t.id));
    for (const tab of this.snapshot.tabs)
      if (!ids.has(tab.id)) {
        if (tab.id.startsWith("draft:") && !this.#nodeIds.has(tab.id) && !this.#busy.has(tab.id))
          this.#update({ tabs: this.snapshot.tabs.filter((t) => t.id !== tab.id) });
        else if (this.#rows.has(this.#nodeIds.get(tab.id) ?? tab.id))
          void this.#act(tab.id, { case: "close", value: true });
      }
    this.#update({
      tabs: this.snapshot.tabs.map((tab) => ({
        ...tab,
        pane: layout.tabs.find((t) => t.id === tab.id)?.pane,
      })),
      active: ids.has(layout.active ?? "") ? layout.active : this.snapshot.active,
      panes: layout.panes?.slice(0, MAX_VIEWS),
    });
    this.#views();
  }
  async navigate(id: string, url: string, action: "address" | "back" | "forward") {
    if (action === "address") {
      let target: URL;
      try {
        target = new URL(url);
      } catch {
        this.#update({ error: "Enter an HTTP or HTTPS address." });
        return;
      }
      if (
        !["http:", "https:"].includes(target.protocol) ||
        target.username ||
        target.password ||
        url.length > 8192
      ) {
        this.#update({ error: "Enter an HTTP or HTTPS address without credentials." });
        return;
      }
    }
    if (!this.snapshot.tabs.some((t) => t.id === id) || this.#busy.has(id) || !this.#remote) return;
    if (!id.startsWith("draft:") || this.#nodeIds.has(id))
      return this.#act(
        id,
        action === "address"
          ? { case: "navigate", value: url }
          : { case: "go", value: action === "back" ? -1 : 1 },
      );
    if (action !== "address") return;
    const remote = this.#remote,
      generation = this.#generation;
    this.#busy.add(id);
    try {
      const tab = await commandWithin((sig) => openBrowserPage(withSignal(remote, sig), url), {
        ms: COMMAND_TIMEOUT_MS,
        remote,
        onLate: (lateTab) => {
          if (generation !== this.#generation) return;
          if (!this.#uncertain.has(id)) return;
          this.#nodeIds.set(id, lateTab.id);
          this.#busy.delete(id);
          this.#uncertain.delete(id);
          this.#update({ active: id, uncertain: [...this.#uncertain], error: "" });
          this.#sync();
        },
      });
      if (generation !== this.#generation) return;
      this.#nodeIds.set(id, tab.id);
      this.#busy.delete(id);
      this.#update({
        active: id,
        error: "",
      });
      this.#sync();
    } catch (cause) {
      if (generation !== this.#generation) return;
      if (cause instanceof Failure) this.#busy.delete(id);
      else this.#uncertain.add(id);
      this.#update({ uncertain: [...this.#uncertain] });
      if (generation === this.#generation)
        this.#update({
          error: `Browser open outcome unknown or refused: ${String(cause)}. Check the Node tabs before opening again.`,
        });
    }
  }
  reload(id: string) {
    return this.#act(id, { case: "reload", value: true });
  }
  async #act(id: string, kind: Parameters<typeof actOnBrowserPage>[2]) {
    if (!this.#remote || !this.#rows.has(this.#nodeIds.get(id) ?? id) || this.#busy.has(id)) return;
    const remote = this.#remote;
    const generation = this.#generation;
    this.#busy.add(id);
    try {
      await commandWithin(
        (sig) => actOnBrowserPage(withSignal(remote, sig), this.#nodeIds.get(id) ?? id, kind),
        {
          ms: COMMAND_TIMEOUT_MS,
          remote,
          onLate: () => {
            if (generation !== this.#generation || !this.#uncertain.has(id)) return;
            this.#busy.delete(id);
            this.#uncertain.delete(id);
            this.#update({ uncertain: [...this.#uncertain], error: "" });
          },
        },
      );
      if (generation === this.#generation) {
        this.#busy.delete(id);
        this.#update({ error: "" });
      }
    } catch (cause) {
      if (generation !== this.#generation) return;
      if (cause instanceof Failure) this.#busy.delete(id);
      else this.#uncertain.add(id);
      this.#update({ uncertain: [...this.#uncertain] });
      if (generation === this.#generation)
        this.#update({
          error: `Browser action outcome unknown or refused: ${String(cause)}. Do not repeat it until reconciled.`,
        });
    }
  }
  adoptCurrentTabs() {
    // The action's outcome is not kept to ask for. This is an explicit abandonment,
    // not an assertion that the lost action ran and never a replay.
    for (const id of this.#uncertain) {
      this.#busy.delete(id);
      if (id.startsWith("draft:") && !this.#nodeIds.has(id))
        this.snapshot = {
          ...this.snapshot,
          tabs: this.snapshot.tabs.filter((tab) => tab.id !== id),
        };
    }
    this.#uncertain.clear();
    this.#update({ uncertain: [], error: "" });
    this.#sync();
  }
  stopInstallationWait() {
    this.#installation?.abort();
  }
  async installation(download = false) {
    if (!this.#remote || this.snapshot.installing || (download && this.snapshot.installUnknown))
      return;
    const remote = this.#remote;
    const generation = this.#generation;
    const controller = new AbortController();
    this.#installation = controller;
    const { signal } = controller;
    this.#update({ installing: true, error: "" });
    try {
      // Downloading the browser is a slow operation: do not cut it off with a short timeout.
      const installation = await (download
        ? commandWithin((sig) => downloadBrowser(withSignal(remote, sig)), {
            remote,
            signal,
            ms: 300_000,
          })
        : readWithin((sig) => checkBrowser(withSignal(remote, sig)), {
            ms: READ_TIMEOUT_MS,
            signal,
          }));
      if (generation === this.#generation) this.#update({ installation, installUnknown: false });
    } catch (cause) {
      if (generation === this.#generation)
        this.#update({
          installUnknown: download,
          error: download
            ? `Browser installation response lost or refused: ${String(cause)}. Check browser status before downloading again.`
            : `Could not check browser status: ${String(cause)}. Try again.`,
        });
    } finally {
      if (this.#installation === controller) this.#installation = undefined;
      if (generation === this.#generation) this.#update({ installing: false });
    }
  }
  #consoleShown = new Map<string, boolean>();
  console(id: string, shown: boolean) {
    if (!this.snapshot.tabs.some((tab) => tab.id === id) || this.#consoleShown.get(id) === shown)
      return;
    this.#consoleShown.set(id, shown);
    return this.input(id, create(BrowserInputSchema, { kind: { case: "console", value: shown } }));
  }
  #mediaSendingGen?: number;
  // A channel frame has no command ID to query. Retain one answer per Node
  // tab across view changes, even when the sender stops waiting.
  #mediaAnswers = new WeakMap<Remote, Map<string, string>>();
  async answerMedia(audio?: File | "device", video?: File | "device", signal?: AbortSignal) {
    if (this.#mediaSendingGen === this.#generation)
      throw new Error("A media answer is already sending.");
    const held = this.snapshot.media;
    if (!held?.request.ask) return;
    const feed = this.#feeds.get(held.tab);
    const remote = this.#remote;
    if (!remote || !feed?.view) throw new Error("Reconnect the browser view first.");
    const tab = this.#nodeIds.get(held.tab) ?? held.tab;
    const answers = this.#mediaAnswers.get(remote) ?? new Map<string, string>();
    if (answers.get(tab) === held.request.ask)
      throw new Uncertain(new Uint8Array(), "The previous media response is still unconfirmed.");
    if (!answers.has(tab) && answers.size >= MAX_TABS)
      throw new Error("Wait for the browser tabs to sync.");
    const generation = this.#generation;
    this.#mediaSendingGen = generation;
    let dispatched = false;
    let sentAnswer = false;
    const send = (input: BrowserInput) => {
      // The browser appends file chunks. Even an interrupted first chunk
      // must not be sent twice for one request.
      dispatched = true;
      answers.set(tab, held.request.ask);
      this.#mediaAnswers.set(remote, answers);
      sentAnswer = input.kind.case === "mediaAnswer";
      return feed.view!.send(input);
    };
    try {
      for (const [file, isVideo] of [
        [audio, false],
        [video, true],
      ] as const) {
        if (!file) continue;
        if (isVideo ? !held.request.askVideo : !held.request.askAudio)
          throw new Error("The page did not request this media source.");
        if (file === "device") continue;
        if (file.size > 8 * 1024 * 1024 || !file.size)
          throw new Error("Media files must be between one byte and 8 MiB.");
        for (let at = 0; at < file.size; at += 128 * 1024) {
          if (signal?.aborted) throw new Error("Media upload was cancelled.");
          if (this.snapshot.media !== held) throw new Error("The page's media request changed.");
          const data = new Uint8Array(await file.slice(at, at + 128 * 1024).arrayBuffer());
          if (this.snapshot.media !== held) throw new Error("The page's media request changed.");
          await withinControl(
            () =>
              send(
                create(BrowserInputSchema, {
                  kind: {
                    case: "mediaFile",
                    value: {
                      video: isVideo,
                      type: file.type,
                      data,
                      last: at + 128 * 1024 >= file.size,
                    },
                  },
                }),
              ),
            { ms: COMMAND_TIMEOUT_MS, signal },
          ).result;
        }
      }
      if (this.snapshot.media !== held) throw new Error("The page's media request changed.");
      if (signal?.aborted) throw new CancelledError();
      await withinControl(
        async (_, stop) => {
          await send(
            create(BrowserInputSchema, {
              kind: {
                case: "mediaAnswer",
                value: {
                  ask: held.request.ask,
                  audio:
                    audio === "device"
                      ? BrowserMediaSource.DEVICE
                      : audio
                        ? BrowserMediaSource.FILE
                        : BrowserMediaSource.UNSPECIFIED,
                  video:
                    video === "device"
                      ? BrowserMediaSource.DEVICE
                      : video
                        ? BrowserMediaSource.FILE
                        : BrowserMediaSource.UNSPECIFIED,
                },
              },
            }),
          );
          // Wait for the Node's media stream to move past this request
          // before enabling any device.
          const stillAsked = () =>
            this.snapshot.media?.tab === held.tab &&
            this.snapshot.media.request.ask === held.request.ask;
          if (stop.aborted || !stillAsked()) return;
          await new Promise<void>((resolve) => {
            const check = () => {
              if (!stop.aborted && stillAsked()) return;
              this.#listeners.delete(check);
              stop.removeEventListener("abort", check);
              resolve();
            };
            this.#listeners.add(check);
            stop.addEventListener("abort", check, { once: true });
          });
        },
        { ms: COMMAND_TIMEOUT_MS, signal },
      ).result;
      if (this.#feeds.get(held.tab) !== feed) throw new Error("The browser view changed.");
    } catch (cause) {
      if (!dispatched) throw cause;
      throw new Uncertain(
        new Uint8Array(),
        sentAnswer
          ? "The media permission outcome is unknown. Do not repeat it."
          : "The media upload outcome is unknown. No permission answer was sent.",
      );
    } finally {
      if (this.#mediaSendingGen === generation) this.#mediaSendingGen = undefined;
    }
  }
  #endViews() {
    this.#consoleShown.clear();
    for (const feed of this.#feeds.values()) feed.view?.end();
    this.#feeds.clear();
  }
  #views() {
    const tabs = new Set(this.snapshot.tabs.map((tab) => tab.id));
    for (const id of this.#consoleShown.keys()) if (!tabs.has(id)) this.#consoleShown.delete(id);
    const wanted = new Set(
      this.#visible
        ? [...new Set([this.snapshot.active, ...(this.snapshot.panes ?? []).map((p) => p.active)])]
            .filter((id): id is string => !!id && this.#rows.has(this.#nodeIds.get(id) ?? id))
            .slice(0, MAX_VIEWS)
        : [],
    );
    if (this.snapshot.media && !wanted.has(this.snapshot.media.tab))
      this.#update({ media: undefined });
    for (const [id, feed] of this.#feeds)
      if (!wanted.has(id)) {
        this.#consoleShown.delete(id);
        feed.view?.end();
        this.#feeds.delete(id);
      }
    for (const id of wanted) if (!this.#feeds.has(id)) void this.#view(id);
  }
  async #view(id: string) {
    if (!this.#remote || this.#opening >= MAX_VIEWS) return;
    const generation = this.#generation;
    this.#opening++;
    let waiting = true;
    const feed: { view?: PageView; sending: number } = { sending: 0 };
    this.#feeds.set(id, feed);
    const current = () => this.#feeds.get(id) === feed;
    try {
      const quality = this.#quality;
      const node = this.#remote;
      const view = await readWithin(
        (sig) => viewBrowserPage(withSignal(node, sig), this.#nodeIds.get(id) ?? id, [], quality),
        { release: (late) => late.end() },
      );
      if (generation === this.#generation) this.#opening--;
      waiting = false;
      feed.view = view;
      if (this.#consoleShown.get(id))
        await view.send(create(BrowserInputSchema, { kind: { case: "console", value: true } }));
      if (!current()) {
        view.end();
        return;
      }
      if (quality !== this.#quality)
        await this.input(
          id,
          create(BrowserInputSchema, { kind: { case: "quality", value: this.#quality } }),
        );
      while (current()) {
        const screen = await view.next();
        if (!screen || !current()) break;
        const old = this.snapshot.tabs.find((t) => t.id === id)?.remote ?? {};
        const remote: BrowserRemote = { ...old };
        if (screen.kind.case === "frame") {
          const frame = screen.kind.value;
          if (frame.jpeg.length > 8 * 1024 * 1024 || frame.width > 8192 || frame.height > 8192)
            throw new Error("Browser frame exceeds limits.");
          const encoded = await encodeFile(frame.jpeg, current);
          if (encoded === undefined || !current()) break;
          remote.frame = {
            src: `data:image/jpeg;base64,${encoded}`,
            width: frame.width,
            height: frame.height,
          };
        } else if (screen.kind.case === "cursor") remote.cursor = screen.kind.value;
        else if (screen.kind.case === "caret") remote.caret = screen.kind.value;
        else if (screen.kind.case === "dialog") {
          const dialog = screen.kind.value;
          remote.dialog = ["alert", "confirm", "prompt", "beforeunload"].includes(dialog.type)
            ? {
                type: dialog.type as NonNullable<BrowserRemote["dialog"]>["type"],
                message: dialog.message,
                defaultText: dialog.defaultText,
              }
            : undefined;
        } else if (screen.kind.case === "select") {
          const select = screen.kind.value;
          remote.select =
            select.box && select.options.length
              ? {
                  box: select.box,
                  options: select.options.slice(0, 1024),
                  multiple: select.multiple,
                }
              : undefined;
        } else if (screen.kind.case === "console") {
          const messages = screen.kind.value.messages.slice(-200).map((message) => ({
            id: message.id,
            level: (["error", "warning", "info", "log"].includes(message.level)
              ? message.level
              : "log") as "error" | "warning" | "info" | "log",
            text: message.text.slice(0, 16384),
            source: message.source.slice(0, 1024),
          }));
          this.#update({
            tabs: this.snapshot.tabs.map((tab) =>
              tab.id === id ? { ...tab, console: messages } : tab,
            ),
          });
          continue;
        } else if (screen.kind.case === "media") {
          const tab = this.#nodeIds.get(id) ?? id;
          const answers = this.#mediaAnswers.get(node);
          // Request numbers restart on navigation. Only a new state from
          // this tab can retire the previous answer.
          const media = screen.kind.value;
          if (answers?.get(tab) !== media.ask) answers?.delete(tab);
          const active = media.ask || media.sendAudio || media.sendVideo;
          if (!active && this.snapshot.media?.tab !== id) continue;
          this.#update({
            media: active
              ? { tab: id, request: media, submitted: answers?.get(tab) === media.ask }
              : undefined,
          });
          continue;
        } else continue;
        this.#update({
          tabs: this.snapshot.tabs.map((t) => (t.id === id ? { ...t, remote, running: true } : t)),
        });
      }
    } catch (cause) {
      if (current()) this.#update({ error: String(cause) });
    } finally {
      if (waiting && generation === this.#generation) this.#opening--;
      feed.view?.end();
      if (current()) {
        this.#feeds.delete(id);
        if (this.snapshot.media?.tab === id) this.#update({ media: undefined });
        this.#update({
          tabs: this.snapshot.tabs.map((t) => (t.id === id ? { ...t, running: false } : t)),
        });
      }
    }
  }
  async copy(id: string, cut: boolean) {
    if (!this.#remote || !this.#feeds.has(id)) return undefined;
    const remote = this.#remote;
    const value = await commandWithin(
      (sig) => copySelection(withSignal(remote, sig), this.#nodeIds.get(id) ?? id, cut),
      { remote },
    );
    return value.text.length <= 1024 * 1024 ? value.text : undefined;
  }
  async input(id: string, input: BrowserInput) {
    if (toBinary(BrowserInputSchema, input).length > 256 * 1024) {
      this.#update({ error: "Browser input exceeds limits." });
      return;
    }
    const feed = this.#feeds.get(id);
    if (!feed?.view) return;
    if (feed.sending >= 16) {
      this.#update({ error: "Browser input queue is full." });
      return;
    }
    feed.sending++;
    try {
      await feed.view.send(input);
    } catch (cause) {
      this.#update({ error: String(cause) });
    } finally {
      feed.sending--;
    }
  }
}
