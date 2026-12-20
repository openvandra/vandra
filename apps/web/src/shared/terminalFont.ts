// The font this device shows terminals in, chosen here and kept here, as
// which fonts a device has and what size reads well on its screen are
// its own: a family it has installed, or the app's monospace; a size in
// pixels, or the app's.
export interface TerminalFontChoice {
  family: string;
  size: number | undefined;
}

export const terminalSizes = [10, 11, 12, 13, 14, 15, 16, 18, 20];

// The face, in app.css, that draws the icons prompts take from Nerd
// Fonts (Powerline arrows, branch and OS marks) where the font has none.
export const symbolsFamily = "Symbols Nerd Font Mono";

const key = "vandra.terminalFont";
const maxFamily = 64;

// familyName is a name as typed, made one font name: quotes, escapes and
// separators could otherwise end the name and add to the font list.
export const familyName = (typed: string) =>
  [...typed]
    .filter((c) => c >= " " && c !== "\u007f" && !`"'\\,;{}<>`.includes(c))
    .join("")
    .trim()
    .slice(0, maxFamily)
    .trim();

// fontFamily is the list a terminal draws with: the chosen family, then
// the app's, then the icons none of them has.
export const fontFamily = (choice: TerminalFontChoice, base: string) =>
  [choice.family && `"${choice.family}"`, base, `"${symbolsFamily}"`].filter(Boolean).join(", ");

export function parseChoice(saved: string | null | undefined): TerminalFontChoice {
  let value: unknown;
  try {
    value = JSON.parse(saved ?? "null");
  } catch {
    value = null;
  }
  const v = (value ?? {}) as { family?: unknown; size?: unknown };
  return {
    family: typeof v.family === "string" ? familyName(v.family) : "",
    size: terminalSizes.find((s) => s === v.size),
  };
}

export interface TerminalFont {
  get(): TerminalFontChoice;
  set(choice: TerminalFontChoice): void;
  subscribe(listener: () => void): () => void;
}

export function terminalFontOf(store?: Pick<Storage, "getItem" | "setItem">): TerminalFont {
  let choice = parseChoice(store?.getItem(key));
  const listeners = new Set<() => void>();
  return {
    get: () => choice,
    set(next) {
      choice = parseChoice(JSON.stringify(next));
      try {
        store?.setItem(key, JSON.stringify(choice));
      } catch {
        // The choice holds for this page when storage is unavailable.
      }
      for (const l of listeners) l();
    },
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
  };
}

export const terminalFont = terminalFontOf(globalThis.localStorage);
