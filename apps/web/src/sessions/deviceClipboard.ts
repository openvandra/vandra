import { type BrowserClipboard, type Clip, clipboardLimits } from "@vandra/app";

// copyToDevice puts what a copy gave on this device's clipboard. Its text
// goes at once, as a ClipboardItem of a promise, which keeps the gesture
// that asked for it where the device needs one; richer formats go after,
// where the device takes them late. It answers with the text the caller
// is to write itself, where none could be written here.
export async function copyToDevice(
  copied: Promise<BrowserClipboard | undefined>,
  read: (copied: BrowserClipboard) => Promise<Clip>,
  clipboard: Clipboard | undefined = navigator.clipboard,
): Promise<string | undefined> {
  let wrote = Promise.resolve(false);
  if (clipboard && typeof ClipboardItem !== "undefined") {
    const text = copied.then((c) => {
      if (!c?.text) throw new Error("nothing was copied");
      return new Blob([c.text], { type: "text/plain" });
    });
    wrote = clipboard.write([new ClipboardItem({ "text/plain": text })]).then(
      () => true,
      () => false,
    );
  }
  const c = await copied;
  if (!c?.text) return undefined;
  const written = await wrote;
  if (c.id && clipboard) {
    const clip = await read(c);
    if ((clip.html || clip.png) && (await writeFormats(clipboard, clip))) return undefined;
  }
  return written ? undefined : c.text;
}

// writeFormats writes clip in each format the device takes.
async function writeFormats(clipboard: Clipboard, clip: Clip): Promise<boolean> {
  if (typeof ClipboardItem === "undefined") return false;
  const takes = (type: string) => ClipboardItem.supports?.(type) ?? true;
  const formats: Record<string, Blob> = {};
  const add = (type: string, data: BlobPart | undefined) => {
    if (data !== undefined && takes(type)) formats[type] = new Blob([data], { type });
  };
  add("text/plain", clip.text);
  add("text/html", clip.html);
  add("image/png", clip.png as Uint8Array<ArrayBuffer> | undefined);
  return clipboard.write([new ClipboardItem(formats)]).then(
    () => true,
    () => false,
  );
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

