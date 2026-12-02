import { type BrowserClipboard, type Clip, clipboardLimits } from "@vandra/app";
import type { BrowserRemoteCopy, BrowserRemoteInput } from "@/components/browser";

// remoteCopy is a copy from a remote page, as its panel writes it to this
// device's clipboard: its text as the Node answers, and its other formats
// once read from the Node, where it copied any.
export function remoteCopy(
  copied: Promise<BrowserClipboard | undefined>,
  read: (copied: BrowserClipboard) => Promise<Clip>,
): BrowserRemoteCopy {
  return {
    text: copied.then((c) => c?.text || undefined),
    formats: copied.then(async (c) => {
      if (!c?.id) return undefined;
      const clip = await read(c);
      return {
        html: clip.html,
        image: clip.png && new Blob([clip.png as Uint8Array<ArrayBuffer>], { type: "image/png" }),
      };
    }),
  };
}

type Paste = Extract<BrowserRemoteInput, { type: "paste" }>;

// pasteClip is what a paste carries, as the Node takes it: its text, its
// HTML, and its first PNG picture; a format past its limit is left out.
export async function pasteClip(paste: Paste): Promise<Clip> {
  const clip: Clip = { text: paste.text };
  if (paste.html && new TextEncoder().encode(paste.html).length <= clipboardLimits["text/html"])
    clip.html = paste.html;
  const png = paste.files.find(
    (f) => f.type === "image/png" && f.size <= clipboardLimits["image/png"],
  );
  if (png) clip.png = new Uint8Array(await png.arrayBuffer());
  return clip;
}
