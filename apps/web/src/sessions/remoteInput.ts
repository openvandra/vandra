import { create } from "@bufbuild/protobuf";
import {
  type BrowserInput,
  BrowserInputSchema,
  type BrowserMediaSource,
  BrowserQuality,
} from "@vandra/app";
import type { BrowserModifiers, BrowserRemoteInput } from "@/components/browser";
import type { Quality } from "../shared/pictureQuality.ts";

const buttons = ["left", "middle", "right"];

// A line and a page of wheel scrolling, in CSS pixels, for a wheel that
// counts in them.
const linePixels = 40;
const pagePixels = 800;

function modifierBits(m: BrowserModifiers): number {
  return (m.alt ? 1 : 0) | (m.ctrl ? 2 : 0) | (m.meta ? 4 : 0) | (m.shift ? 8 : 0);
}

// browserInput is what a person did on a remote page, as the Node's
// browser takes it; undefined for what it takes nothing of.
export function browserInput(input: BrowserRemoteInput): BrowserInput | undefined {
  const of = (kind: Parameters<typeof create<typeof BrowserInputSchema>>[1]) =>
    create(BrowserInputSchema, kind);
  switch (input.type) {
    case "pointer":
      return of({
        kind: {
          case: "pointer",
          value: {
            type: input.action,
            x: input.x,
            y: input.y,
            button: input.action === "move" ? "" : (buttons[input.button] ?? ""),
            buttons: input.buttons,
            clickCount: input.clickCount,
            modifiers: modifierBits(input.modifiers),
          },
        },
      });
    case "wheel": {
      const scale = input.deltaMode === 1 ? linePixels : input.deltaMode === 2 ? pagePixels : 1;
      return of({
        kind: {
          case: "wheel",
          value: {
            x: input.x,
            y: input.y,
            deltaX: input.deltaX * scale,
            deltaY: input.deltaY * scale,
            modifiers: modifierBits(input.modifiers),
          },
        },
      });
    }
    case "key":
      return of({
        kind: {
          case: "key",
          value: {
            type: input.action,
            key: input.key,
            code: input.code,
            keyCode: input.keyCode,
            modifiers: modifierBits(input.modifiers),
            repeat: input.repeat,
            text: input.action === "down" ? (input.text ?? "") : "",
          },
        },
      });
    case "composition":
      if (input.action === "start") return undefined;
      // Its end commits its text, or with none takes the composition away.
      if (input.action === "end" && input.text !== "")
        return of({ kind: { case: "text", value: input.text } });
      return of({
        kind: {
          case: "composition",
          value: {
            text: input.action === "end" ? "" : input.text,
            selectionStart: input.selectionStart ?? input.text.length,
            selectionEnd: input.selectionEnd ?? input.text.length,
          },
        },
      });
    case "text":
      return of({ kind: { case: "text", value: input.text } });
    case "resize":
      return of({
        kind: {
          case: "resize",
          value: {
            width: Math.round(input.width),
            height: Math.round(input.height),
            devicePixelRatio: input.devicePixelRatio,
          },
        },
      });
    case "select":
      return of({ kind: { case: "select", value: { values: input.values } } });
    case "select-cancel":
      return of({ kind: { case: "select", value: { cancel: true } } });
    case "dialog":
      return of({
        kind: { case: "dialog", value: { accept: input.accept, text: input.text ?? "" } },
      });
    default:
      return undefined;
  }
}

// followConsole asks for the page's console messages, or no more.
export function followConsole(on: boolean): BrowserInput {
  return create(BrowserInputSchema, { kind: { case: "console", value: on } });
}

// mediaAnswer answers a page's asking ask with where what it hears and
// sees comes from; neither refuses.
export function mediaAnswer(
  ask: string,
  audio: BrowserMediaSource,
  video: BrowserMediaSource,
): BrowserInput {
  return create(BrowserInputSchema, {
    kind: { case: "mediaAnswer", value: { ask, audio, video } },
  });
}

// mediaChunk is sound from the microphone, at rate, or a camera's JPEG.
export function mediaChunk(data: Uint8Array, video: boolean, rate = 0): BrowserInput {
  return create(BrowserInputSchema, {
    kind: { case: "mediaChunk", value: { video, data, sampleRate: rate } },
  });
}

// mediaFile is a part of a file to play as the microphone or camera.
export function mediaFile(
  video: boolean,
  type: string,
  data: Uint8Array,
  last: boolean,
): BrowserInput {
  return create(BrowserInputSchema, {
    kind: { case: "mediaFile", value: { video, type, data, last } },
  });
}

const qualityValues: Record<Quality, BrowserQuality> = {
  auto: BrowserQuality.AUTO,
  "save-data": BrowserQuality.SAVE_DATA,
  sharp: BrowserQuality.SHARP,
};

// browserQuality is the picture this browser asks of a page, as the Node
// takes it.
export const browserQuality = (q: Quality): BrowserQuality => qualityValues[q];
