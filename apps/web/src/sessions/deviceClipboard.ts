import { type Clip, clipboardLimits } from "@vandra/app";

// writeDeviceClipboard puts clip on this device's clipboard, in the
// formats it takes; where it takes only text, or refuses, its text.
export async function writeDeviceClipboard(clip: Clip): Promise<void> {
  const clipboard = navigator.clipboard;
  if (!clipboard) return;
  if ((clip.html || clip.png) && typeof ClipboardItem !== "undefined") {
    const takes = (type: string) => ClipboardItem.supports?.(type) ?? true;
    const formats: Record<string, Blob> = {};
    const add = (type: string, data: BlobPart | undefined) => {
      if (data !== undefined && takes(type)) formats[type] = new Blob([data], { type });
    };
    add("text/plain", clip.text);
    add("text/html", clip.html);
    add("image/png", clip.png as Uint8Array<ArrayBuffer> | undefined);
    try {
      await clipboard.write([new ClipboardItem(formats)]);
      return;
    } catch {}
  }
  await clipboard.writeText(clip.text).catch(() => {});
}

// RichPaste is what a paste carries beyond its text, within limits.
export interface RichPaste {
  html?: string;
  png?: File;
}

// richPaste is what data carries beyond its text; undefined if nothing.
export function richPaste(data: DataTransfer): RichPaste | undefined {
  const rich: RichPaste = {};
  const html = data.getData("text/html");
  if (html && new TextEncoder().encode(html).length <= clipboardLimits["text/html"])
    rich.html = html;
  const png = [...data.files].find(
    (f) => f.type === "image/png" && f.size <= clipboardLimits["image/png"],
  );
  if (png) rich.png = png;
  return rich.html || rich.png ? rich : undefined;
}
