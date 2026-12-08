import { Download01Icon, LinkSquare02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { type ReactNode, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { useAgentAppMainCovered } from "@/components/agent-app/agent-app";
import { MediaViewer, type MediaViewerLabels } from "@/components/media-viewer";
import { Empty } from "@/components/ui/empty";
import { Spinner } from "@/components/ui/spinner";
import { ViewerTool } from "@/components/viewer";
import { ViewerOverlay, type ViewerOverlayLabels } from "@/components/viewer-overlay";
import { t } from "../shared/messages.ts";
import { ComposerFocusCovered } from "./composerFocus.ts";
import {
  type ConversationImage,
  conversationImages,
  imageAlt,
  stripItems,
  toRead,
} from "./conversationImages.ts";
import { SHOWN } from "./imageCache.ts";
import { askAbove, failed, ImagesContext, type OpenImage, OpenImageContext } from "./images.tsx";
import { mediaFileName } from "./mediaFileName.ts";
import type { ToolImage } from "./model.ts";
import { useShow } from "./preview.tsx";
import type { Row } from "./turns.ts";

// ahead bounds the images read ahead for the strip, under the image
// cache's; the others are listed, and read when picked.
const ahead = 48;

// ImageOverlay shows an image of the conversation over the window, all of
// them beside it and dock, the conversation's composer, under it.
export function ImageOverlay({
  rows,
  dock,
  children,
}: {
  rows: readonly Row[];
  dock?: ReactNode;
  children: ReactNode;
}) {
  const covered = useContext(ComposerFocusCovered);
  const panelCovered = useAgentAppMainCovered();
  const cache = useContext(ImagesContext);
  const show = useShow();
  const [opened, setOpened] = useState<ConversationImage>();
  const [open, setOpen] = useState(false);
  const [srcs, setSrcs] = useState<Record<string, string>>({});
  const [reading, setReading] = useState<ReadonlySet<string>>(new Set());
  // The one shown, whole, once read: till then, as the strip has it.
  const [whole, setWhole] = useState<{ blob: string; src: string }>();
  const all = useMemo(() => conversationImages(rows), [rows]);
  const at = all.findIndex((c) => c.image.blob === opened?.image.blob);
  // A source the cache let go of is revoked: read again, not shown.
  const held = (image: ToolImage) => srcs[image.blob] !== undefined && !!cache?.has(image, SHOWN);

  // read reads an image as the strip and the conversation show it, or
  // touches it in the cache where it is held; one being read for the
  // first time shows as loading.
  const read = useCallback(
    (image: ToolImage) => {
      if (!cache) return;
      const fresh = !cache.has(image, SHOWN);
      if (fresh) setReading((r) => new Set(r).add(image.blob));
      cache
        .url(image, SHOWN)
        .catch(() => failed)
        .then((src) => {
          setSrcs((s) => (s[image.blob] === src ? s : { ...s, [image.blob]: src }));
          if (fresh)
            setReading((r) => {
              const next = new Set(r);
              next.delete(image.blob);
              return next;
            });
        });
    },
    [cache],
  );

  // Those near the one shown the reader would not be asked to load.
  const near = useMemo(
    () => toRead(all, at, ahead, (c) => c.image.size < askAbove || !!cache?.has(c.image, SHOWN)),
    [all, at, cache],
  );
  // The one shown is read whole, to look at closely.
  const shownImage = open ? opened?.image : undefined;
  useEffect(() => {
    if (!cache || !shownImage) return;
    let current = true;
    cache.url(shownImage).then(
      (src) => current && setWhole({ blob: shownImage.blob, src }),
      () => {},
    );
    return () => {
      current = false;
    };
  }, [cache, shownImage]);
  useEffect(() => {
    if (open) for (const { image } of near) read(image);
  }, [open, near, read]);

  const shown = Object.fromEntries(
    all.flatMap((c) => (held(c.image) ? [[c.image.blob, srcs[c.image.blob]!]] : [])),
  );
  const items = stripItems(all, shown, reading, imageAlt, failed);
  const src = !opened
    ? undefined
    : whole?.blob === opened.image.blob && cache?.has(opened.image)
      ? whole.src
      : held(opened.image) || srcs[opened.image.blob] === failed
        ? srcs[opened.image.blob]
        : undefined;
  const alt = opened ? imageAlt(opened) : "";
  const openImage = useMemo<OpenImage>(
    () => (image, src) => {
      setSrcs((s) => (s[image.image.blob] === src ? s : { ...s, [image.image.blob]: src }));
      setOpened(image);
      setOpen(true);
    },
    [],
  );

  return (
    <OpenImageContext value={openImage}>
      <ComposerFocusCovered value={covered || panelCovered || open}>
        {children}
      </ComposerFocusCovered>
      <ViewerOverlay
        open={open && opened !== undefined}
        onOpenChange={setOpen}
        label={alt}
        items={items}
        value={opened?.image.blob}
        onValueChange={(blob) => {
          const next = all.find((c) => c.image.blob === blob);
          if (!next) return;
          setOpened(next);
          if (!held(next.image)) read(next.image);
        }}
        {...(show && opened && src
          ? {
              onOpenInPanel: () => {
                setOpen(false);
                show({
                  id: `image:${opened.image.blob}`,
                  title: alt,
                  content: {
                    type: "image",
                    src,
                    alt,
                    ...(opened.image.width && opened.image.height
                      ? { width: opened.image.width, height: opened.image.height }
                      : {}),
                  },
                });
              },
            }
          : {})}
        dock={dock}
        labels={
          {
            close: t("image.close"),
            openInPanel: t("image.openInPanel"),
            items: t("image.items"),
            previous: t("image.previous"),
            next: t("image.next"),
          } satisfies ViewerOverlayLabels
        }
      >
        {opened &&
          (src ? (
            <MediaViewer
              kind="image"
              name={alt}
              src={src}
              alt={alt}
              {...(opened.image.width && opened.image.height
                ? { width: opened.image.width, height: opened.image.height }
                : {})}
              {...(all.length > 1 && at >= 0
                ? { position: { index: at + 1, count: all.length } }
                : {})}
              actions={
                <>
                  {/* Saved here too: of several, a thumbnail has no actions. */}
                  <ViewerTool
                    label={t("image.download")}
                    nativeButton={false}
                    render={<a href={src} download={mediaFileName(opened.image)} />}
                  >
                    <HugeiconsIcon icon={Download01Icon} strokeWidth={2} />
                  </ViewerTool>
                  <ViewerTool
                    label={t("image.open")}
                    nativeButton={false}
                    render={<a href={src} target="_blank" rel="noreferrer" />}
                  >
                    <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} />
                  </ViewerTool>
                </>
              }
              labels={
                {
                  copyImage: t("image.copy"),
                  copied: t("image.copied"),
                  copyFailed: t("image.copyFailed"),
                  failed: () => t("image.failed"),
                } satisfies Partial<MediaViewerLabels>
              }
            />
          ) : (
            <Empty>
              <Spinner />
            </Empty>
          ))}
      </ViewerOverlay>
    </OpenImageContext>
  );
}
