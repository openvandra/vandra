import { expect, it } from "vitest";
import { fontFamily, terminalFontOf } from "./terminalFont.ts";

function memory() {
  const m = new Map<string, string>();
  return {
    getItem: (k: string) => m.get(k) ?? null,
    setItem: (k: string, v: string) => void m.set(k, v),
  };
}

const base = `"SF Mono", ui-monospace, monospace`;

it("draws prompt icons with the bundled symbols where no font has them", () => {
  expect(fontFamily({ family: "", size: undefined }, base)).toBe(
    `"SF Mono", ui-monospace, monospace, "Symbols Nerd Font Mono"`,
  );
  expect(fontFamily({ family: "MesloLGS NF", size: 13 }, base)).toBe(
    `"MesloLGS NF", "SF Mono", ui-monospace, monospace, "Symbols Nerd Font Mono"`,
  );
});

it("keeps each device's font and size, and only sizes and one font name it can use", () => {
  const store = memory();
  const font = terminalFontOf(store);
  expect(font.get()).toEqual({ family: "", size: undefined });
  font.set({ family: "  Iosevka Term ", size: 16 });
  expect(terminalFontOf(store).get()).toEqual({ family: "Iosevka Term", size: 16 });
  // A typed name cannot close its quotes and add to the list.
  font.set({ family: `x", url(evil); "y`, size: 7 });
  const kept = terminalFontOf(store).get();
  expect(kept).toEqual({ family: "x url(evil) y", size: undefined });
  expect(fontFamily(kept, base).startsWith(`"x url(evil) y", `)).toBe(true);
  store.setItem("vandra.terminalFont", "{not json");
  expect(terminalFontOf(store).get()).toEqual({ family: "", size: undefined });
});
