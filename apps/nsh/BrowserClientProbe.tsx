import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  BrowserActSchema,
  BrowserInputSchema,
  BrowserOpenSchema,
  BrowserQuality,
  BrowserScreenSchema,
  BrowserTabSchema,
  BrowserViewSchema,
} from "@vandra/app";
import { keymap, mount, Storage, View } from "nsh";
import { Window } from "nsh/desktop";
import { BrowserPage } from "./src/BrowserPage.tsx";
import { NativeBrowser } from "./src/client/browser.ts";
import { answering } from "./src/fixture-remote.ts";

mount(() => {
  let changed = () => {};
  let sequence = 0;
  const pages = new Map<string, { urls: string[]; index: number }>();
  const row = (id: string) => {
    const page = pages.get(id)!;
    return create(BrowserTabSchema, {
      id,
      url: page.urls[page.index],
      title: `Synthetic ${id}`,
      canBack: page.index > 0,
      canForward: page.index < page.urls.length - 1,
    });
  };
  const client = new NativeBrowser();
  client.attach({
    mirror: (_: string, fn: () => void) => {
      changed = fn;
      return {
        rows: () =>
          Array.from(pages.keys(), (id) => ({ data: toBinary(BrowserTabSchema, row(id)) })),
        close: () => {},
      };
    },
    ...answering(async (name, data) => {
      if (name === "browser.open") {
        const request = fromBinary(BrowserOpenSchema, data);
        const id = `tab-${++sequence}`;
        pages.set(id, { urls: [request.url], index: 0 });
        changed();
        return toBinary(BrowserTabSchema, row(id));
      }
      const request = fromBinary(BrowserActSchema, data);
      const page = pages.get(request.tab)!;
      void Storage.setItem(
        "browser-intent",
        JSON.stringify({ id: request.tab, kind: request.kind }),
      );
      switch (request.kind.case) {
        case "navigate":
          page.urls = page.urls.slice(0, page.index + 1);
          page.urls.push(request.kind.value);
          page.index++;
          break;
        case "go":
          page.index += request.kind.value;
          break;
        case "close":
          pages.delete(request.tab);
          break;
      }
      changed();
      return new Uint8Array();
    }),
    openChannel: async (_name: string, data: Uint8Array) => {
      void Storage.setItem("browser-quality", String(fromBinary(BrowserViewSchema, data).quality));
      let first = true;
      let end: (value: null) => void = () => {};
      return {
        recv: () => {
          if (first) {
            first = false;
            return Promise.resolve(
              toBinary(
                BrowserScreenSchema,
                create(BrowserScreenSchema, {
                  kind: {
                    case: "frame",
                    value: {
                      jpeg: Uint8Array.from(
                        atob(
                          "/9j/2wCEAA0JCgsKCA0LCgsODg0PEyAVExISEyccHhcgLikxMC4pLSwzOko+MzZGNywtQFdBRkxOUlNSMj5aYVpQYEpRUk8BDg4OExETJhUVJk81LTVPT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT09PT//AABEIAAQABAMBIgACEQEDEQH/xAGiAAABBQEBAQEBAQAAAAAAAAAAAQIDBAUGBwgJCgsQAAIBAwMCBAMFBQQEAAABfQECAwAEEQUSITFBBhNRYQcicRQygZGhCCNCscEVUtHwJDNicoIJChYXGBkaJSYnKCkqNDU2Nzg5OkNERUZHSElKU1RVVldYWVpjZGVmZ2hpanN0dXZ3eHl6g4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2drh4uPk5ebn6Onq8fLz9PX29/j5+gEAAwEBAQEBAQEBAQAAAAAAAAECAwQFBgcICQoLEQACAQIEBAMEBwUEBAABAncAAQIDEQQFITEGEkFRB2FxEyIygQgUQpGhscEJIzNS8BVictEKFiQ04SXxFxgZGiYnKCkqNTY3ODk6Q0RFRkdISUpTVFVWV1hZWmNkZWZnaGlqc3R1dnd4eXqCg4SFhoeIiYqSk5SVlpeYmZqio6Slpqeoqaqys7S1tre4ubrCw8TFxsfIycrS09TV1tfY2dri4+Tl5ufo6ery8/T19vf4+fr/2gAMAwEAAhEDEQA/AOdooorvOI//2Q==",
                        ),
                        (c) => c.charCodeAt(0),
                      ),
                      width: 400,
                      height: 300,
                    },
                  },
                }),
              ),
            );
          }
          return new Promise<null>((resolve) => {
            end = resolve;
          });
        },
        send: async (data: Uint8Array) => {
          const input = fromBinary(BrowserInputSchema, data);
          if (input.kind.case === "quality")
            void Storage.setItem("browser-quality", String(input.kind.value));
          void Storage.setItem(
            "browser-input",
            fromBinary(BrowserInputSchema, data).kind.case ?? "",
          );
        },
        abandon: () => end(null),
      };
    },
  } as unknown as Remote);
  client.watch((state) => void Storage.setItem("browser-state", JSON.stringify(state)));
  keymap.bind(
    { "mod+shift+q": () => client.quality(BrowserQuality.SAVE_DATA) },
    { when: "always", overFocused: true },
  );
  client.newTab();
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="browser-client"
      title="Synthetic browser"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <View class="flex-1">
        <BrowserPage client={client} />
      </View>
    </Window>
  );
});
