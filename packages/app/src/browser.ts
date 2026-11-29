import type { Channel, Remote } from "@bowl42/keywire/state";
import { create, fromBinary, type MessageInitShape, toBinary } from "@bufbuild/protobuf";
import {
  BrowserActSchema as ActSchema,
  type Browser,
  type BrowserActSchema,
  BrowserFrameabilitySchema,
  BrowserFrameableSchema,
  type BrowserInput,
  BrowserInputSchema,
  BrowserOpenSchema,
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
export async function openBrowserPage(client: Remote, url: string): Promise<BrowserTab> {
  const args = toBinary(BrowserOpenSchema, create(BrowserOpenSchema, { url }));
  return decodeBrowserTab(await client.query("browser.open", args));
}

// actOnBrowserPage navigates, reloads, closes or recolours page tab.
export async function actOnBrowserPage(
  client: Remote,
  tab: string,
  kind: NonNullable<MessageInitShape<typeof BrowserActSchema>["kind"]>,
): Promise<void> {
  await client.query("browser.act", toBinary(ActSchema, create(ActSchema, { tab, kind })));
}

// selectedText is the text selected in page tab.
export async function selectedText(client: Remote, tab: string): Promise<string> {
  const args = toBinary(BrowserSelectionSchema, create(BrowserSelectionSchema, { tab }));
  return fromBinary(BrowserSelectedSchema, await client.query("browser.selection", args)).text;
}

// frameable says whether url lets a page of another site frame it, as
// the Node's machine is told.
export async function frameable(client: Remote, url: string): Promise<boolean> {
  const args = toBinary(BrowserFrameableSchema, create(BrowserFrameableSchema, { url }));
  return fromBinary(BrowserFrameabilitySchema, await client.query("browser.frameable", args))
    .frameable;
}

// checkBrowser has the Node look for a browser now, as one installed since.
export async function checkBrowser(client: Remote): Promise<Browser> {
  return decodeBrowser(await client.query("browser.check", new Uint8Array()));
}

// downloadBrowser has a Node with no browser fetch one.
export async function downloadBrowser(client: Remote): Promise<Browser> {
  return decodeBrowser(await client.query("browser.download", new Uint8Array()));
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
): Promise<PageView> {
  const ch: Channel = await client.openChannel(
    "browser.view",
    toBinary(BrowserViewSchema, create(BrowserViewSchema, { tab, codecs })),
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
