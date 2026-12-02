import { Failure, type Remote } from "@bowl42/keywire/state";
import { create } from "@bufbuild/protobuf";
import {
  actOnBrowserPage,
  type BrowserInput,
  BrowserInputSchema,
  type BrowserMedia,
  type BrowserTab,
  BrowserTabSchema,
  openBrowserPage,
  type PageView,
  readClipboard,
  viewBrowserPage,
} from "@vandra/app";
import { useEffect, useMemo, useRef, useState } from "react";
import type { BrowserAgent, BrowserConsoleMessage, BrowserRemote } from "@/components/browser";
import { pictureQuality } from "../shared/pictureQuality.ts";
import { watchBrowserViewing } from "./browserViewing.ts";
import { copyToDevice } from "./deviceClipboard.ts";
import { MediaBridge } from "./MediaBridge.tsx";
import { browserQuality } from "./remoteInput.ts";
import { RemoteVideo, videoCodecs } from "./remoteVideo.ts";

// reviewDelay is how long a lost view waits before looking again.
const reviewDelay = 1000;

// RemoteShown is how a remote page looks now: its frame and what goes
// with it, what an agent does in it, its console; error, why it did not
// open.
type RemoteShown = {
  remote: BrowserRemote;
  agent?: BrowserAgent | undefined;
  console?: BrowserConsoleMessage[] | undefined;
  error?: string | undefined;
};

// RemoteFeed is what a remote page tells the panel and how it takes input.
export type RemoteFeed = {
  show: (shown: RemoteShown) => void;
  // opened names the Node's page, once open.
  opened: (tab: BrowserTab) => void;
  // refused says the Node opened no page: missing, as it has no browser
  // yet; else as it runs none.
  refused: (missing: boolean) => void;
  // input is set while the page takes input, and cleared after.
  input: (send: ((input: BrowserInput) => void) | undefined) => void;
};

// ViewFeed is a feed with the page's microphone and camera as this
// device has them: none while it is not looked at.
type ViewFeed = RemoteFeed & { media: (media: BrowserMedia | undefined) => void };

// RemotePage opens url in the Node's browser for as long as it is mounted,
// closing it after, and streams it while shown. A page it adopts stays
// open after: it is its opener's, an agent's or a page's, and closes only
// when closed in the panel.
export function RemotePage({
  client,
  url,
  adopt,
  shown,
  feed,
}: {
  client: Remote;
  url: string;
  // adopt is a page the Node opened itself, shown instead of opening url.
  adopt?: string | undefined;
  shown: boolean;
  feed: RemoteFeed;
}) {
  const [media, setMedia] = useState<BrowserMedia>();
  const [send, setSend] = useState<(input: BrowserInput) => void>();
  // biome-ignore lint/correctness/useExhaustiveDependencies: feed is stable by contract
  const viewFeed = useMemo<ViewFeed>(
    () => ({
      ...feed,
      input: (to) => {
        feed.input(to);
        setSend(() => to);
      },
      media: setMedia,
    }),
    [],
  );
  const tab = useNodePage(client, url, adopt, feed);
  // Looked at, or hearing or seeing this device: the view stays open.
  const sending = !!(media?.sendAudio || media?.sendVideo);
  useView(client, shown || sending ? tab : undefined, viewFeed, shown);
  return (
    <MediaBridge state={shown || sending ? media : undefined} send={send} site={siteOf(url)} />
  );
}

// siteOf is url's host, as a page asking for media is named.
function siteOf(url: string): string {
  try {
    return new URL(url).host;
  } catch {
    return url;
  }
}

// useNodePage opens url on the Node, and closes it when done, unless it
// adopted it.
function useNodePage(
  client: Remote,
  url: string,
  adopt: string | undefined,
  feed: RemoteFeed,
): string | undefined {
  const [tab, setTab] = useState<string>();
  // biome-ignore lint/correctness/useExhaustiveDependencies: opened once per address; feed is stable by contract
  useEffect(() => {
    let alive = true;
    let opened: string | undefined;
    const opening = adopt
      ? Promise.resolve(create(BrowserTabSchema, { id: adopt, url }))
      : openBrowserPage(client, url);
    opening.then(
      (t) => {
        opened = t.id;
        if (!alive) {
          void actOnBrowserPage(client, t.id, { case: "close", value: true }).catch(() => {});
          return;
        }
        feed.opened(t);
        setTab(t.id);
      },
      (e: unknown) => {
        if (!alive) return;
        if (
          e instanceof Failure &&
          (e.code === "missing" || e.code === "unavailable" || e.code === "not_found")
        )
          feed.refused(e.code === "missing");
        else feed.show({ remote: {}, error: e instanceof Error ? e.message : String(e) });
      },
    );
    return () => {
      alive = false;
      if (opened && !adopt)
        void actOnBrowserPage(client, opened, { case: "close", value: true }).catch(() => {});
    };
  }, [client, url, adopt]);
  return tab;
}

// useView streams page tab while there is one, looking again after the
// connection is lost.
function useView(client: Remote, tab: string | undefined, feed: ViewFeed, visible: boolean) {
  const active = useRef(visible);
  const reportViewing = useRef<(() => void) | undefined>(undefined);
  useEffect(() => {
    active.current = visible;
    reportViewing.current?.();
  }, [visible]);
  // biome-ignore lint/correctness/useExhaustiveDependencies: feed is stable by contract
  useEffect(() => {
    if (!tab) return;
    let alive = true;
    let view: PageView | undefined;
    let stopViewing: (() => void) | undefined;
    const urls: string[] = [];
    const remote: BrowserRemote = {};
    // The console is there to open, its messages followed once it is.
    const shown: RemoteShown = { remote, console: [] };
    const show = () => feed.show({ ...shown, remote: { ...remote } });
    const answer = (input: BrowserInput) => {
      // A dialog answered is gone at once; the page may open another.
      if (input.kind.case === "dialog") {
        remote.dialog = undefined;
        show();
      }
      if (input.kind.case === "select") {
        remote.select = undefined;
        show();
      }
      void view?.send(input).catch(() => {});
    };
    // video draws the page while it streams as video, on its canvas.
    let video: RemoteVideo | undefined;
    void (async () => {
      const codecs = await videoCodecs();
      while (alive) {
        try {
          view = await viewBrowserPage(client, tab, codecs, browserQuality(pictureQuality.quality));
          if (!alive) break;
          feed.input(answer);
          const current = view;
          // A picture chosen while it is looked at goes at once.
          const asked = pictureQuality.subscribe(() => {
            const value = browserQuality(pictureQuality.quality);
            void current
              .send(create(BrowserInputSchema, { kind: { case: "quality", value } }))
              .catch(() => {});
          });
          const activity = watchBrowserViewing(
            () => active.current,
            (viewing) => {
              void current
                .send(create(BrowserInputSchema, { kind: { case: "viewing", value: viewing } }))
                .catch(() => {});
            },
          );
          reportViewing.current = activity.refresh;
          stopViewing = () => {
            asked();
            activity.close();
            if (reportViewing.current === activity.refresh) reportViewing.current = undefined;
          };
          for (;;) {
            const s = await view.next();
            if (!s || !alive) break;
            if (s.kind.case === "video") {
              const v = s.kind.value;
              if (!video) {
                const drawing = new RemoteVideo(
                  () => {
                    // Shown once it has a picture; the frame before stays till then.
                    remote.frame = { canvas: drawing.canvas, width: v.width, height: v.height };
                    show();
                  },
                  // It cannot go on: looking again starts from a key piece.
                  () => current.end(),
                  () => {
                    void current
                      .send(
                        create(BrowserInputSchema, {
                          kind: { case: "keyframe", value: true },
                        }),
                      )
                      .catch(() => {});
                  },
                );
                video = drawing;
              }
              const f = remote.frame;
              if (f?.canvas && (f.width !== v.width || f.height !== v.height)) {
                remote.frame = { canvas: f.canvas, width: v.width, height: v.height };
                show();
              }
              video.piece(v);
              continue;
            }
            if (s.kind.case === "frame") {
              const f = s.kind.value;
              const src = URL.createObjectURL(
                new Blob([f.jpeg as Uint8Array<ArrayBuffer>], { type: "image/jpeg" }),
              );
              // The frame before stays until this one is decoded.
              urls.push(src);
              while (urls.length > 2) URL.revokeObjectURL(urls.shift()!);
              remote.frame = { src, width: f.width, height: f.height };
            } else if (s.kind.case === "clipboard") {
              const focused =
                active.current && document.visibilityState === "visible" && document.hasFocus();
              // A copy the page emptied empties this one too.
              if (focused && !s.kind.value.text)
                void navigator.clipboard?.writeText("").catch(() => {});
              else if (focused)
                void copyToDevice(Promise.resolve(s.kind.value), (c) =>
                  readClipboard(client, tab, c),
                ).then((text) => {
                  if (text) void navigator.clipboard?.writeText(text).catch(() => {});
                });
              continue;
            } else if (s.kind.case === "cursor") {
              remote.cursor = s.kind.value;
            } else if (s.kind.case === "caret") {
              const b = s.kind.value;
              remote.caret =
                b.width || b.height
                  ? { x: b.x, y: b.y, width: b.width, height: b.height }
                  : undefined;
            } else if (s.kind.case === "select") {
              const sel = s.kind.value;
              const b = sel.box;
              remote.select =
                sel.options.length && b
                  ? {
                      box: { x: b.x, y: b.y, width: b.width, height: b.height },
                      multiple: sel.multiple,
                      options: sel.options.map((o) => ({
                        label: o.label,
                        value: o.value,
                        disabled: o.disabled,
                        selected: o.selected,
                      })),
                    }
                  : undefined;
            } else if (s.kind.case === "agent") {
              const a = s.kind.value;
              const b = a.target;
              shown.agent = a.action
                ? {
                    action: a.action,
                    ...(b && (b.width || b.height)
                      ? {
                          target: { x: b.x, y: b.y, width: b.width, height: b.height },
                          cursor: { x: b.x + b.width / 2, y: b.y + b.height / 2 },
                        }
                      : {}),
                  }
                : undefined;
            } else if (s.kind.case === "console") {
              shown.console = s.kind.value.messages.map((m) => ({
                id: m.id,
                level: m.level as BrowserConsoleMessage["level"],
                text: m.text,
                ...(m.source ? { source: m.source } : {}),
              }));
            } else if (s.kind.case === "media") {
              feed.media(s.kind.value);
              continue;
            } else if (s.kind.case === "dialog") {
              const d = s.kind.value;
              remote.dialog = d.type
                ? {
                    type: d.type as NonNullable<BrowserRemote["dialog"]>["type"],
                    message: d.message,
                    defaultText: d.defaultText,
                  }
                : undefined;
            }
            show();
          }
        } catch (e) {
          // The page closed on the Node: nothing to look at again.
          if (e instanceof Failure && (e.code === "not_found" || e.code === "forbidden")) break;
        } finally {
          stopViewing?.();
          stopViewing = undefined;
          feed.input(undefined);
          feed.media(undefined);
          view?.end();
          // The next view's video starts anew, from its key piece.
          video?.close();
          video = undefined;
        }
        if (alive) await new Promise((r) => setTimeout(r, reviewDelay));
      }
    })();
    return () => {
      alive = false;
      stopViewing?.();
      view?.end();
      video?.close();
      for (const src of urls) URL.revokeObjectURL(src);
    };
  }, [client, tab]);
}
