import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import type { Channel, Remote } from "@openvandra/keywire/state";
import { API, declared, query } from "./api.ts";
import { commandResult } from "./command.ts";
import {
  BrowserActSchema as ActSchema,
  type Browser,
  type BrowserActSchema,
  type BrowserClipboard,
  BrowserClipboardDataSchema,
  BrowserClipboardReadSchema,
  BrowserClipboardSchema,
  BrowserConsoleRequestSchema,
  type BrowserConsoleResult,
  BrowserConsoleResultSchema,
  BrowserEvaluatedSchema,
  BrowserEvaluateSchema,
  BrowserFrameabilitySchema,
  BrowserFrameableSchema,
  type BrowserInput,
  BrowserInputSchema,
  BrowserMediaRequestSchema,
  BrowserOpenSchema,
  type BrowserOutline,
  BrowserOutlineSchema,
  BrowserQuality,
  BrowserSchema,
  type BrowserScreen,
  BrowserScreenSchema,
  type BrowserScreenshot,
  BrowserScreenshotRequestSchema,
  BrowserScreenshotSchema,
  BrowserSelectedSchema,
  BrowserSelectionSchema,
  type BrowserTab,
  BrowserTabSchema,
  BrowserTabsSchema,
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
  return decodeBrowserTab(await commandResult(client, declared(API.browserOpen).name, args));
}

// listBrowserPages lists the pages open in the Node's browser.
export async function listBrowserPages(client: Pick<Remote, "query">): Promise<BrowserTab[]> {
  return fromBinary(
    BrowserTabsSchema,
    await client.query(declared(API.browserList).name, new Uint8Array()),
  ).tabs;
}

// browserOutline reads a page's accessibility outline.
export async function browserOutline(
  client: Pick<Remote, "query">,
  tab: string,
): Promise<BrowserOutline> {
  return query(client, API.browserOutline, { tab });
}

// browserScreenshot captures a JPEG snapshot of a page.
export async function browserScreenshot(
  client: Pick<Remote, "query">,
  tab: string,
  quality = 80,
): Promise<BrowserScreenshot> {
  const args = toBinary(
    BrowserScreenshotRequestSchema,
    create(BrowserScreenshotRequestSchema, { tab, quality }),
  );
  return fromBinary(
    BrowserScreenshotSchema,
    await client.query(declared(API.browserScreenshot).name, args),
  );
}

// actOnBrowserPage acts on page tab (navigate, go, reload, close, dark, click, type).
export async function actOnBrowserPage(
  client: Pick<Remote, "command">,
  tab: string,
  kind: NonNullable<MessageInitShape<typeof BrowserActSchema>["kind"]>,
  outline = false,
): Promise<BrowserOutline | undefined> {
  const res = await commandResult(
    client,
    declared(API.browserAct).name,
    toBinary(ActSchema, create(ActSchema, { tab, kind, outline })),
  );
  return res.length > 0 ? fromBinary(BrowserOutlineSchema, res) : undefined;
}

// evaluateBrowserPage runs a JavaScript expression in page tab and returns its JSON value.
export async function evaluateBrowserPage(
  client: Pick<Remote, "command">,
  tab: string,
  expression: string,
): Promise<string> {
  const args = toBinary(BrowserEvaluateSchema, create(BrowserEvaluateSchema, { tab, expression }));
  return fromBinary(
    BrowserEvaluatedSchema,
    await commandResult(client, declared(API.browserEvaluate).name, args),
  ).value;
}

// browserConsole starts or stops following a page's console and returns buffered messages.
export async function browserConsole(
  client: Pick<Remote, "command">,
  tab: string,
  stop = false,
): Promise<BrowserConsoleResult> {
  const args = toBinary(
    BrowserConsoleRequestSchema,
    create(BrowserConsoleRequestSchema, { tab, stop }),
  );
  return fromBinary(
    BrowserConsoleResultSchema,
    await commandResult(client, declared(API.browserConsole).name, args),
  );
}

// setBrowserMedia configures synthetic microphone/camera files on page tab.
export async function setBrowserMedia(
  client: Pick<Remote, "command">,
  tab: string,
  microphone = "",
  camera = "",
): Promise<void> {
  const args = toBinary(
    BrowserMediaRequestSchema,
    create(BrowserMediaRequestSchema, { tab, microphone, camera }),
  );
  await commandResult(client, declared(API.browserMedia).name, args);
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
    await commandResult(client, declared(API.browserSelection).name, args),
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
        await client.query(declared(API.browserClipboard).name, args),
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
  return fromBinary(
    BrowserFrameabilitySchema,
    await client.query(declared(API.browserFrameable).name, args),
  ).frameable;
}

// checkBrowser has the Node look for a browser now, as one installed since.
export async function checkBrowser(client: Pick<Remote, "command">): Promise<Browser> {
  return decodeBrowser(
    await commandResult(client, declared(API.browserCheck).name, new Uint8Array()),
  );
}

// downloadBrowser has a Node with no browser fetch one.
export async function downloadBrowser(client: Pick<Remote, "command">): Promise<Browser> {
  return decodeBrowser(
    await commandResult(client, declared(API.browserDownload).name, new Uint8Array()),
  );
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
    declared(API.browserView).name,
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
