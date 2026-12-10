import type { Channel, Remote } from "@bowl42/keywire/state";
import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import { commandResult } from "./command.ts";
import {
  BrowserActSchema as ActSchema,
  type Browser,
  type BrowserActSchema,
  type BrowserClipboard,
  BrowserClipboardDataSchema,
  BrowserClipboardReadSchema,
  BrowserClipboardSchema,
  BrowserFrameabilitySchema,
  BrowserFrameableSchema,
  type BrowserInput,
  BrowserInputSchema,
  BrowserOpenSchema,
  BrowserQuality,
  BrowserSchema,
  type BrowserScreen,
  BrowserScreenSchema,
  BrowserSelectedSchema,
  BrowserSelectionSchema,
  type BrowserTab,
  BrowserTabSchema,
  BrowserViewSchema,
} from "./gen/vandra/app/v1/app_pb.ts";

// Collections of the Node's browser: its state, and its pages.
export const browserCollection = "browser";
export const browserTabsCollection = "browser-tabs";

export const decodeBrowser = (data: Uint8Array): Browser => fromBinary(BrowserSchema, data);
export const decodeBrowserTab = (data: Uint8Array): BrowserTab =>
  fromBinary(BrowserTabSchema, data);

// openBrowserPage opens url in a new page of the Node's browser.
export async function openBrowserPage(
  client: Pick<Remote, "command">,
  url: string,
): Promise<BrowserTab> {
  const args = toBinary(BrowserOpenSchema, create(BrowserOpenSchema, { url }));
  return decodeBrowserTab(await commandResult(client, "browser.open", args));
}

// actOnBrowserPage navigates, reloads, closes or recolours page tab.
export async function actOnBrowserPage(
  client: Pick<Remote, "command">,
  tab: string,
  kind: NonNullable<MessageInitShape<typeof BrowserActSchema>["kind"]>,
): Promise<void> {
  await commandResult(client, "browser.act", toBinary(ActSchema, create(ActSchema, { tab, kind })));
}

// copySelection copies what is selected in page tab, or cuts it, for
// this viewer.
export async function copySelection(
  client: Pick<Remote, "command">,
  tab: string,
  cut = false,
): Promise<BrowserClipboard> {
  const args = toBinary(BrowserSelectionSchema, create(BrowserSelectionSchema, { tab, cut }));
  const selected = fromBinary(
    BrowserSelectedSchema,
    await commandResult(client, "browser.selection", args),
  );
  return selected.clipboard ?? create(BrowserClipboardSchema);
}

// Each format a clipboard carries is bounded, as the Node bounds it.
export const clipboardLimits = {
  "text/plain": 1 << 20,
  "text/html": 4 << 20,
  "image/png": 8 << 20,
} as const;
const clipboardPart = 256 << 10;

// Clip is what a clipboard holds, in the formats a page's carries.
export interface Clip {
  text: string;
  html?: string;
  png?: Uint8Array;
}

// readClipboard is what this viewer copied from page tab: with its richer
// formats, read part by part, while the Node lets it; else its text.
export async function readClipboard(
  client: Remote,
  tab: string,
  copied: BrowserClipboard,
): Promise<Clip> {
  const text = { text: copied.text };
  if (!copied.id) return text;
  const read = async (type: keyof typeof clipboardLimits, size: number) => {
    if (size > clipboardLimits[type]) throw new Error(`${type} is too large`);
    const out = new Uint8Array(size);
    for (let at = 0; at < size; ) {
      const args = toBinary(
        BrowserClipboardReadSchema,
        create(BrowserClipboardReadSchema, { tab, id: copied.id, type, offset: at }),
      );
      const { data } = fromBinary(
        BrowserClipboardDataSchema,
        await client.query("browser.clipboard", args),
      );
      if (!data.length || at + data.length > size) throw new Error(`${type} changed`);
      out.set(data, at);
      at += data.length;
    }
    return out;
  };
  try {
    const clip: Clip = { ...text };
    if (copied.htmlSize)
      clip.html = new TextDecoder().decode(await read("text/html", copied.htmlSize));
    if (copied.pngSize) clip.png = await read("image/png", copied.pngSize);
    return clip;
  } catch {
    return text;
  }
}

// pasteInputs paste clip into a page, each part within a message; a
// format past its limit is left out.
export function pasteInputs(clip: Clip): BrowserInput[] {
  const id = BigInt(Math.floor(Math.random() * 2 ** 53)) + 1n;
  const formats = (
    [
      ["text/plain", new TextEncoder().encode(clip.text)],
      ["text/html", new TextEncoder().encode(clip.html ?? "")],
      ["image/png", clip.png ?? new Uint8Array()],
    ] as const
  ).filter(([type, data]) => data.length > 0 && data.length <= clipboardLimits[type]);
  const inputs: BrowserInput[] = [];
  for (const [type, data] of formats)
    for (let at = 0; at < data.length; at += clipboardPart)
      inputs.push(
        create(BrowserInputSchema, {
          kind: {
            case: "clipboard",
            value: { id, type, data: data.subarray(at, at + clipboardPart) },
          },
        }),
      );
  const last = inputs.at(-1)?.kind;
  if (last?.case === "clipboard") last.value.last = true;
  return inputs;
}

// frameable says whether url lets a page of another site frame it, as
// the Node's machine is told.
export async function frameable(client: Remote, url: string): Promise<boolean> {
  const args = toBinary(BrowserFrameableSchema, create(BrowserFrameableSchema, { url }));
  return fromBinary(BrowserFrameabilitySchema, await client.query("browser.frameable", args))
    .frameable;
}

// checkBrowser has the Node look for a browser now, as one installed since.
export async function checkBrowser(client: Pick<Remote, "command">): Promise<Browser> {
  return decodeBrowser(await commandResult(client, "browser.check", new Uint8Array()));
}

// downloadBrowser has a Node with no browser fetch one.
export async function downloadBrowser(client: Pick<Remote, "command">): Promise<Browser> {
  return decodeBrowser(await commandResult(client, "browser.download", new Uint8Array()));
}

// PageView is a page of the Node's browser being looked at.
export interface PageView {
  // next resolves with what the page looks like next, or null once the
  // view has ended.
  next(): Promise<BrowserScreen | null>;
  send(input: BrowserInput): Promise<void>;
  end(): void;
}

// viewBrowserPage looks at page tab: its frames and dialogs come, input goes.
export async function viewBrowserPage(
  client: Remote,
  tab: string,
  // codecs are the video codecs this client decodes: the page streams to
  // it as video in one, if the Node can, else in frames.
  codecs: string[] = [],
  // quality is the picture it asks for; the Node decides.
  quality: BrowserQuality = BrowserQuality.UNSPECIFIED,
): Promise<PageView> {
  const ch: Channel = await client.openChannel(
    "browser.view",
    toBinary(BrowserViewSchema, create(BrowserViewSchema, { tab, codecs, quality })),
  );
  return {
    async next() {
      const data = await ch.recv();
      return data === null ? null : fromBinary(BrowserScreenSchema, data);
    },
    send: (input) => ch.send(toBinary(BrowserInputSchema, input)),
    end: () => ch.abandon(),
  };
}
