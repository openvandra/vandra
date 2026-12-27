import { create } from "@bufbuild/protobuf";
import { type BrowserInput, BrowserInputSchema } from "@vandra/app";
import type { BrowserModifiers, BrowserRemoteInput } from "agentui/native";

const buttons = ["left", "middle", "right"];

// A line and a page of wheel scrolling, in CSS pixels, for a wheel that
// counts in them.
const linePixels = 40;
const pagePixels = 800;

function modifierBits(m?: BrowserModifiers | null): number {
  if (!m) return 0;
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
            type: input.action ?? undefined,
            x: input.x ?? undefined,
            y: input.y ?? undefined,
            button: input.action === "move" ? "" : (buttons[input.button ?? -1] ?? ""),
            buttons: input.buttons ?? undefined,
            clickCount: input.clickCount ?? undefined,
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
            x: input.x ?? undefined,
            y: input.y ?? undefined,
            deltaX: (input.deltaX ?? 0) * scale,
            deltaY: (input.deltaY ?? 0) * scale,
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
            type: input.action ?? undefined,
            key: input.key ?? undefined,
            code: input.code ?? undefined,
            keyCode: keyCode(input.code ?? ""),
            modifiers: modifierBits(input.modifiers),
            repeat: input.repeat ?? undefined,
            text: input.action === "down" ? (input.text ?? "") : "",
          },
        },
      });
    case "composition":
      if (input.action === "start") return undefined;
      // Its end commits its text, or with none takes the composition away.
      if (input.action === "end" && input.text)
        return of({ kind: { case: "text", value: input.text ?? "" } });
      return of({
        kind: {
          case: "composition",
          value: {
            text: input.action === "end" ? "" : (input.text ?? undefined),
            selectionStart: input.text?.length ?? 0,
            selectionEnd: input.text?.length ?? 0,
          },
        },
      });
    case "text":
      return of({ kind: { case: "text", value: input.text ?? "" } });
    case "resize":
      if (input.width == null || input.height == null) return undefined;
      return of({
        kind: {
          case: "resize",
          value: {
            width: Math.round(input.width),
            height: Math.round(input.height),
            devicePixelRatio: input.devicePixelRatio ?? undefined,
          },
        },
      });
    case "select":
      return of({ kind: { case: "select", value: { values: input.values ?? [] } } });
    case "select-cancel":
      return of({ kind: { case: "select", value: { cancel: true } } });
    case "dialog":
      return of({
        kind: {
          case: "dialog",
          value: { accept: input.accept ?? undefined, text: input.text ?? "" },
        },
      });
    default:
      return undefined;
  }
}

function keyCode(code: string): number {
  if (/^Key[A-Z]$/.test(code)) return code.charCodeAt(3);
  if (/^Digit[0-9]$/.test(code)) return code.charCodeAt(5);
  if (/^F([1-9]|1[0-2])$/.test(code)) return 111 + Number(code.slice(1));
  return (
    (
      {
        Backspace: 8,
        Tab: 9,
        Enter: 13,
        Escape: 27,
        Space: 32,
        PageUp: 33,
        PageDown: 34,
        End: 35,
        Home: 36,
        ArrowLeft: 37,
        ArrowUp: 38,
        ArrowRight: 39,
        ArrowDown: 40,
        Delete: 46,
        Minus: 189,
        Equal: 187,
        BracketLeft: 219,
        BracketRight: 221,
        Backslash: 220,
        Semicolon: 186,
        Quote: 222,
        Comma: 188,
        Period: 190,
        Slash: 191,
        Backquote: 192,
      } as Record<string, number>
    )[code] ?? 0
  );
}
