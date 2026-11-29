import { describe, expect, it } from "vitest";
import { barMenu, parseBarMessage } from "./barMessage.ts";

describe("parseBarMessage", () => {
  it("reads where the bar is, or that there is none", () => {
    expect(parseBarMessage('{"kind":"verticalBar","edge":"trailing"}')).toEqual({
      edge: "trailing",
    });
    expect(parseBarMessage('{"kind":"verticalBar","edge":"none"}')).toEqual({ edge: null });
    expect(parseBarMessage('{"kind":"verticalBar","edge":"top"}')).toBeNull();
  });

  it("reads taps, only on the bar's own buttons", () => {
    expect(parseBarMessage('{"kind":"bar","do":"area","area":"usage"}')).toEqual({
      action: { do: "area", area: "usage" },
    });
    expect(parseBarMessage('{"kind":"bar","do":"back"}')).toEqual({ action: { do: "back" } });
    expect(parseBarMessage('{"kind":"bar","do":"menu","item":"theme.dark"}')).toEqual({
      action: { do: "menu", item: "theme.dark" },
    });
    expect(parseBarMessage('{"kind":"bar","do":"area","area":"admin"}')).toBeNull();
    expect(parseBarMessage('{"kind":"bar","do":"reload"}')).toBeNull();
  });

  it("leaves what is not the bar's", () => {
    expect(parseBarMessage('{"kind":"nearby","nodes":[]}')).toBeNull();
    expect(parseBarMessage("not json")).toBeNull();
    expect(parseBarMessage("null")).toBeNull();
  });
});

describe("barMenu", () => {
  it("has the theme as a choice and the updates only while one waits", () => {
    const menu = barMenu({ scheme: "dark", sends: false, update: false });
    expect(menu.map((m) => m.id)).toEqual([
      "providers",
      "sharing",
      "scheme.system",
      "scheme.light",
      "scheme.dark",
      "enterSends",
    ]);
    expect(menu.filter((m) => m.checked).map((m) => m.id)).toEqual(["scheme.dark"]);
    expect(barMenu({ scheme: "system", sends: true, update: true }).at(-1)).toEqual({
      id: "update",
    });
  });
});
