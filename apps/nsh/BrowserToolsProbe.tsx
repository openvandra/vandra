import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import {
  BrowserActSchema,
  BrowserInputSchema,
  BrowserOpenSchema,
  BrowserSchema,
  BrowserScreenSchema,
  BrowserState,
  BrowserTabSchema,
} from "@vandra/app";
import { cleanup, mount, Picker, Storage, View } from "nsh";
import { Window } from "nsh/desktop";
import { BrowserPage } from "./src/BrowserPage.tsx";
import { NativeBrowser } from "./src/client/browser.ts";
import { answering } from "./src/fixture-remote.ts";

mount(() => {
  const pickFiles = Picker.pickFiles;
  Picker.pickFiles = async () => [
    {
      file: new File([new Uint8Array(320)], "synthetic.wav", { type: "audio/wav" }),
      name: "synthetic.wav",
      size: 320,
      status: "read" as const,
      type: "audio/wav",
    },
  ];
  cleanup(() => {
    Picker.pickFiles = pickFiles;
  });
  let changed = () => {};
  let sequence = 0;
  let installed = false;
  let lost = true;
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
      if (name === "browser.check" || name === "browser.download") {
        if (name === "browser.download") installed = true;
        return toBinary(
          BrowserSchema,
          create(BrowserSchema, {
            state: installed ? BrowserState.FOUND : BrowserState.MISSING,
            name: installed ? "Synthetic browser" : "",
          }),
        );
      }
      if (name === "browser.open") {
        const request = fromBinary(BrowserOpenSchema, data);
        const id = `tab-${++sequence}`;
        pages.set(id, { urls: [request.url], index: 0 });
        changed();
        if (lost) {
          lost = false;
          throw new Error("Synthetic lost browser open response");
        }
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
    openChannel: async () => {
      let first = true;
      let media = true;
      let resolveNext: ((value: Uint8Array | null) => void) | undefined;
      const messages: Uint8Array[] = [];
      const push = (kind: Parameters<typeof create<typeof BrowserScreenSchema>>[1]) => {
        const bytes = toBinary(BrowserScreenSchema, create(BrowserScreenSchema, kind));
        if (resolveNext) {
          const resolve = resolveNext;
          resolveNext = undefined;
          resolve(bytes);
        } else if (messages.length < 16) messages.push(bytes);
      };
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
          if (media) {
            media = false;
            return Promise.resolve(
              toBinary(
                BrowserScreenSchema,
                create(BrowserScreenSchema, {
                  kind: { case: "media", value: { ask: "synthetic-media", askAudio: true } },
                }),
              ),
            );
          }
          if (messages.length) return Promise.resolve(messages.shift()!);
          return new Promise<Uint8Array | null>((resolve) => {
            resolveNext = resolve;
            end = resolve;
          });
        },
        send: async (data: Uint8Array) => {
          const input = fromBinary(BrowserInputSchema, data);
          if (input.kind.case === "console" && input.kind.value)
            push({
              kind: {
                case: "console",
                value: {
                  messages: [{ id: "log", level: "log", text: "Synthetic console message" }],
                },
              },
            });
          if (input.kind.case === "mediaChunk") {
            void Storage.setItem(
              input.kind.value.video ? "camera-frame" : "microphone-frame",
              String(input.kind.value.data.length),
            );
          }
          if (input.kind.case === "mediaFile")
            void Storage.setItem("media-file", String(input.kind.value.data.length));
          if (input.kind.case === "mediaAnswer") {
            void Storage.setItem("media-answer", String(input.kind.value.audio));
            push({
              kind: {
                case: "media",
                value:
                  input.kind.value.audio === 2
                    ? { ask: "synthetic-devices", askAudio: true, askVideo: true }
                    : {
                        sendAudio: input.kind.value.audio === 1,
                        sendVideo: input.kind.value.video === 1,
                      },
              },
            });
          }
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
  client.newTab();
  return (
    <Window
      titleBar={{ style: "hidden" }}
      id="browser-client"
      title="Synthetic browser"
      defaultSize={{ width: 1100, height: 760 }}
    >
      <View class="flex-1">
        <BrowserPage
          client={client}
          microphone={{
            start: async () => 1,
            next: async () => {
              await new Promise((resolve) => setTimeout(resolve, 50));
              return btoa("\0\0");
            },
            stop: async () => {},
          }}
          camera={{
            start: async () => 2,
            next: async () => {
              await new Promise((resolve) => setTimeout(resolve, 100));
              return btoa("synthetic-jpeg");
            },
            stop: async () => {},
          }}
        />
      </View>
    </Window>
  );
});
