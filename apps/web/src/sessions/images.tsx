import { Image01Icon, ImageNotFound01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { createContext, useContext, useEffect, useRef, useState } from "react";
import { MediaGallery, type MediaGalleryLabels, type MediaImage } from "@/components/media-gallery";
import {
  Attachment,
  AttachmentContent,
  AttachmentMedia,
  AttachmentTitle,
  AttachmentTrigger,
} from "@/components/ui/attachment";
import { MessageMention, MessageMentionLabel } from "@/components/user-message";
import { t } from "../shared/messages.ts";
import { type ConversationImage, imageAlt } from "./conversationImages.ts";
import { type ImageCache, SHOWN } from "./imageCache.ts";
import { MediaActions } from "./MediaActions.tsx";
import type { ToolImage } from "./model.ts";

export const ImagesContext = createContext<ImageCache | null>(null);

// OpenImage opens one of the conversation's images over the window, src
// the image as read.
export type OpenImage = (image: ConversationImage, src: string) => void;

export const OpenImageContext = createContext<OpenImage | undefined>(undefined);

// useOpenImage is how an image opens over the window; undefined where
// nothing shows it so.
const useOpenImage = () => useContext(OpenImageContext);

// askAbove is the size from which an image is read only when the reader
// asks for it.
export const askAbove = 5 << 20;
// near is how close to the screen images start to be read.
const near = "400px";
// failed is a source that does not load, which the gallery shows as such.
export const failed = "data:,";

const megabytes = (bytes: number) =>
  new Intl.NumberFormat(undefined, {
    style: "unit",
    unit: "megabyte",
    maximumFractionDigits: 1,
  }).format(bytes / 2 ** 20);

// useNear says whether the element has come near the screen; once it has,
// it stays so.
function useNear<E extends Element>() {
  const ref = useRef<E>(null);
  const [seen, setSeen] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el || seen) return;
    const o = new IntersectionObserver((es) => es.some((e) => e.isIntersecting) && setSeen(true), {
      rootMargin: near,
    });
    o.observe(el);
    return () => o.disconnect();
  }, [seen]);
  return [ref, seen] as const;
}

// ToolImages shows the pictures a tool gave back, or the user sent (no
// tool), read once they come near the screen; each opens a viewer, over
// the window where there is one. Large ones wait for the reader to ask.
export function ToolImages({ images, tool }: { images: ToolImage[]; tool?: string }) {
  const openImage = useOpenImage();
  const conversational = (im: ToolImage) => ({
    image: im,
    n: images.indexOf(im) + 1,
    of: images.length,
    ...(tool === undefined ? {} : { tool }),
  });
  const [ref, seen] = useNear<HTMLDivElement>();
  const held = images.filter((im) => im.blob);
  const { srcs, wanted, ask } = useSources(held, seen);
  return (
    <div ref={ref} className="grid grid-cols-1 gap-2">
      {held.length > 0 && (
        <MediaGallery
          {...(openImage
            ? {
                onOpen: (image: MediaImage) => {
                  const im = held.find((h) => h.blob === image.id);
                  if (im && image.src) openImage(conversational(im), image.src);
                },
              }
            : {})}
          items={held.map((im) => {
            const src = srcs[im.blob];
            const alt = imageAlt(conversational(im));
            // A video an agent showed plays in its card.
            const kind = im.mediaType.startsWith("video/")
              ? { kind: "video" as const, title: im.name ?? alt }
              : { alt };
            // Once read, and read as it is.
            const actions =
              src !== undefined && src !== failed ? (
                <MediaActions key="actions" image={im} src={src} />
              ) : undefined;
            return {
              id: im.blob,
              ...kind,
              ...(actions ? { actions } : {}),
              ...(im.width && im.height ? { width: im.width, height: im.height } : {}),
              ...(src !== undefined
                ? { src }
                : wanted(im)
                  ? { status: "pending" as const }
                  : {
                      status: "deferred" as const,
                      fileSize: megabytes(im.size),
                      onLoadRequest: () => ask(im),
                    }),
            };
          })}
          labels={
            {
              more: (n) => t("image.more", { n: String(n) }),
              position: (n, total) => t("image.position", { n: String(n), total: String(total) }),
              previous: t("image.previous"),
              next: t("image.next"),
              image: t("image.title"),
              failed: () => t("image.failed"),
              pending: t("image.loading"),
              copyImage: t("image.copy"),
              copied: t("image.copied"),
              copyFailed: t("image.copyFailed"),
              openImage: t("image.open"),
              transcript: t("image.transcript"),
              play: t("image.play"),
              pause: t("image.pause"),
              mute: t("image.mute"),
              unmute: t("image.unmute"),
              fullScreen: t("image.fullScreen"),
              seek: t("image.seek"),
              close: t("image.close"),
              load: (kind) =>
                t(
                  kind === "image"
                    ? "image.load"
                    : kind === "video"
                      ? "image.loadVideo"
                      : "image.loadRecording",
                ),
            } satisfies MediaGalleryLabels
          }
        />
      )}
      {held.length < images.length && (
        <p className="text-muted-foreground text-sm">{t("image.later")}</p>
      )}
    </div>
  );
}

// useSources reads the images once seen, but those of askAbove or more
// only once asked for: wanted says which are read, or to be.
function useSources(held: ToolImage[], seen: boolean) {
  const cache = useContext(ImagesContext);
  const [asked, setAsked] = useState<ReadonlySet<string>>(new Set());
  const [srcs, setSrcs] = useState<Record<string, string>>({});
  const wanted = (im: ToolImage) =>
    asked.has(im.blob) ||
    im.size < askAbove ||
    cache?.has(im, SHOWN) ||
    srcs[im.blob] !== undefined;
  // The images to read, as a value, so a new array of the same reads none.
  const spec = seen ? JSON.stringify(held.filter(wanted)) : "[]";
  useEffect(() => {
    const list = JSON.parse(spec) as ToolImage[];
    let current = true;
    // Shown till this goes: the cache lets go only of images none shows.
    const shown = cache ? list.map((im) => cache.show(im, SHOWN)) : [];
    for (const im of list) {
      const url = cache ? cache.url(im, SHOWN) : Promise.reject(new Error("no image cache"));
      url
        .catch(() => failed)
        .then((src) => {
          if (current) setSrcs((s) => (s[im.blob] === src ? s : { ...s, [im.blob]: src }));
        });
    }
    return () => {
      current = false;
      for (const done of shown) done();
    };
  }, [spec, cache]);
  const ask = (im: ToolImage) => setAsked((a) => new Set(a).add(im.blob));
  return { srcs, wanted, ask };
}

// useImageSources reads images as thumbnails would show them: srcs has
// each read, by blob, but those failed or of askAbove or more, which wait
// to be asked for.
export function useImageSources(images: ToolImage[]): Record<string, string> {
  const { srcs } = useSources(images, true);
  return Object.fromEntries(Object.entries(srcs).filter(([, src]) => src !== failed));
}

// SentImages shows the pictures the user sent with a message as tiles at
// its end, as they were in the composer; each opens a viewer, and a large
// one is read only once tapped.
export function SentImages({ images }: { images: ToolImage[] }) {
  const openImage = useOpenImage();
  const [ref, seen] = useNear<HTMLDivElement>();
  const held = images.filter((im) => im.blob);
  const { srcs, wanted, ask } = useSources(held, seen);
  return (
    <div ref={ref} className="flex flex-wrap justify-end gap-2 self-end">
      {held.map((im) => {
        const shown = { image: im, n: images.indexOf(im) + 1, of: images.length };
        const src = srcs[im.blob];
        const broken = src === failed;
        const open =
          src === undefined
            ? wanted(im)
              ? undefined
              : () => ask(im)
            : !broken && openImage
              ? () => openImage(shown, src)
              : undefined;
        return (
          <Attachment
            key={im.blob}
            variant="tile"
            state={
              broken ? "error" : src === undefined ? (wanted(im) ? "processing" : "idle") : "done"
            }
          >
            <AttachmentMedia variant={src && !broken ? "image" : "icon"}>
              {src && !broken ? (
                <img src={src} alt="" />
              ) : (
                <HugeiconsIcon icon={broken ? ImageNotFound01Icon : Image01Icon} strokeWidth={2} />
              )}
            </AttachmentMedia>
            <AttachmentContent>
              <AttachmentTitle>{imageAlt(shown)}</AttachmentTitle>
            </AttachmentContent>
            {open && (
              <AttachmentTrigger
                aria-label={src === undefined ? t("image.load") : imageAlt(shown)}
                onClick={open}
              />
            )}
          </Attachment>
        );
      })}
    </div>
  );
}

// SentImageMention is a picture the user sent where it sat in the
// message's text, as the composer showed it: its thumbnail and number,
// n of the message's of. It opens a viewer; a large one is read only once
// tapped.
export function SentImageMention({ image, n, of }: { image: ToolImage; n: number; of: number }) {
  const openImage = useOpenImage();
  const [ref, seen] = useNear<HTMLSpanElement>();
  const { srcs, wanted, ask } = useSources(image.blob ? [image] : [], seen);
  const src = srcs[image.blob];
  const broken = src === failed;
  const open = !image.blob
    ? undefined
    : src === undefined
      ? wanted(image)
        ? undefined
        : () => ask(image)
      : !broken && openImage
        ? () => openImage({ image, n, of }, src)
        : undefined;
  return (
    <span ref={ref}>
      <MessageMention
        {...(open ? { onClick: open, "aria-label": imageAlt({ image, n, of }) } : {})}
      >
        {src && !broken ? (
          <img src={src} alt="" />
        ) : (
          <HugeiconsIcon icon={broken ? ImageNotFound01Icon : Image01Icon} strokeWidth={2} />
        )}
        <MessageMentionLabel>
          {of > 1 ? t("image.numbered", { n: String(n) }) : t("image.title")}
        </MessageMentionLabel>
      </MessageMention>
    </span>
  );
}
