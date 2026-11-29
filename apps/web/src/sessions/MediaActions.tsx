import {
  CancelCircleIcon,
  Copy01Icon,
  Download01Icon,
  Tick02Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useEffect, useState } from "react";
import { MediaGalleryAction } from "@/components/media-gallery";
import { t } from "../shared/messages.ts";
import { appCopyFile, copyFileLimit } from "../shared/shell.ts";
import { mediaFileName } from "./mediaFileName.ts";
import type { ToolImage } from "./model.ts";

// MediaActions are what a picture or video an agent showed can be, in
// its card, once read to src.
export function MediaActions({ image, src }: { image: ToolImage; src: string }) {
  const name = mediaFileName(image);
  return (
    <>
      {image.mediaType.startsWith("video/") && (
        <CopyVideoAction src={src} name={name} size={image.size} />
      )}
      <DownloadAction src={src} name={name} />
    </>
  );
}

// DownloadAction saves the picture or video at src, as read, as name.
function DownloadAction({ src, name }: { src: string; name: string }) {
  return (
    <MediaGalleryAction
      label={t("image.download")}
      nativeButton={false}
      render={<a href={src} download={name} />}
    >
      <HugeiconsIcon icon={Download01Icon} strokeWidth={2} />
    </MediaGalleryAction>
  );
}

// CopyVideoAction copies the video at src as a file, where the app can:
// a browser's clipboard holds no video. Nothing elsewhere, or past the
// size the app copies.
function CopyVideoAction({ src, name, size }: { src: string; name: string; size: number }) {
  const [copy] = useState(appCopyFile);
  const [result, setResult] = useState<"copied" | "failed">();
  useEffect(() => {
    if (!result) return;
    const timeout = setTimeout(() => setResult(undefined), 2000);
    return () => clearTimeout(timeout);
  }, [result]);
  if (!copy || size > copyFileLimit) return null;
  const label =
    result === "copied"
      ? t("image.copied")
      : result === "failed"
        ? t("image.copyFailed")
        : t("image.copyVideo");
  return (
    <MediaGalleryAction
      label={label}
      onClick={() =>
        copy(src, name).then(
          () => setResult("copied"),
          () => setResult("failed"),
        )
      }
    >
      <HugeiconsIcon
        icon={
          result === "copied" ? Tick02Icon : result === "failed" ? CancelCircleIcon : Copy01Icon
        }
        strokeWidth={2}
        {...(result === "failed" ? { className: "text-destructive" } : {})}
      />
    </MediaGalleryAction>
  );
}
