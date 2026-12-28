import { describe, expect, it } from "vitest";
import {
  clampCellPixels,
  cssColorToHex,
  isFocusReport,
  isTerminalAutoReply,
  TERMINAL_MAX_CELL_PIXELS,
  TERMINAL_MAX_FILE_NAME,
  terminalExitStatus,
  terminalPutName,
} from "./terminalProtocol.ts";

describe("terminalProtocol", () => {
  it("normalizes CSS colors to #rrggbb", () => {
    expect(cssColorToHex("#abc")).toBe("#aabbcc");
    expect(cssColorToHex("#1A2b3C")).toBe("#1a2b3c");
    expect(cssColorToHex("rgb(26, 26, 26)")).toBe("#1a1a1a");
    expect(cssColorToHex("rgba(255, 0, 128, 0.9)")).toBe("#ff0080");
    expect(cssColorToHex("rgba(0, 0, 0, 0)")).toBe("");
    expect(cssColorToHex("color(srgb 1 0.5 0)")).toBe("#ff8000");
    expect(cssColorToHex("oklch(1 0 0)")).toBe("#ffffff");
    expect(cssColorToHex("oklch(0.205 0 0)")).toBe("#171717");
    expect(cssColorToHex("oklch(0.205 0 0 / 0)")).toBe("");
    expect(cssColorToHex("oklab(0 0 0)")).toBe("#000000");
    expect(cssColorToHex("invalid")).toBe("");
  });

  it("clamps cell pixel dimensions to protocol bounds", () => {
    expect(clampCellPixels(8.4, 15.6)).toEqual({ cellWidth: 8, cellHeight: 16 });
    expect(clampCellPixels(0, 16)).toEqual({ cellWidth: 0, cellHeight: 0 });
    expect(clampCellPixels(5000, 12)).toEqual({
      cellWidth: TERMINAL_MAX_CELL_PIXELS,
      cellHeight: 12,
    });
  });

  it("classifies emulator automatic replies without catching normal user input", () => {
    for (const reply of [
      "\x1b[?1;2c",
      "\x1b[>0;276;0c",
      "\x1b[0n",
      "\x1b[12;34R",
      "\x1b[?12;34R",
      "\x1b[?2048;2$y",
      "\x1b[6;16;8t",
      "\x1b[48;24;80;384;640t",
      "\x1b]10;rgb:e6e6/e6e6/e6e6\x1b\\",
      "\x1b]11;rgb:1a1a/1a1a/1a1a\x07",
      "\x1bP>|xterm.js(5.5.0)\x1b\\",
      "\x1bP1$r0m\x1b\\",
      "\x1b[I",
      "\x1b[O",
    ]) {
      expect(isTerminalAutoReply(reply)).toBe(true);
    }

    for (const userInput of [
      "a",
      "你好",
      "\r",
      "\x1b",
      "\x1b[A",
      "\x1b[200~pasted\x1b[201~",
      "\x1b[<0;10;5M",
    ]) {
      expect(isTerminalAutoReply(userInput)).toBe(false);
    }

    expect(isFocusReport("\x1b[I")).toBe(true);
    expect(isFocusReport("\x1b[O")).toBe(true);
    expect(isFocusReport("\x1b[A")).toBe(false);
  });

  it("maps structured exit reasons and exit codes", () => {
    expect(terminalExitStatus("exited", 0, true)).toEqual({ key: "command.exited" });
    expect(terminalExitStatus("exited", 130, true)).toEqual({
      key: "terminal.exitedCode",
      params: { code: 130 },
    });
    expect(terminalExitStatus("killed", undefined, true)).toEqual({ key: "terminal.killed" });
    expect(terminalExitStatus("signaled", undefined, true)).toEqual({ key: "terminal.signaled" });
    expect(terminalExitStatus("signaled", undefined, true, 15)).toEqual({
      key: "terminal.signaledNum",
      params: { signal: 15 },
    });
    expect(terminalExitStatus("holder_lost", undefined, true)).toEqual({
      key: "terminal.disconnected",
    });
    expect(terminalExitStatus("", undefined, false)).toEqual({ key: "terminal.closed" });
  });

  it("sanitizes pasted and dropped file names safely", () => {
    expect(terminalPutName({ name: "screenshot.png", type: "image/png" })).toBe("screenshot.png");
    expect(terminalPutName({ name: "", type: "image/png" })).toBe("paste.png");
    expect(terminalPutName({ name: "../../.hidden.png", type: "image/png" })).toBe("hidden.png");
    expect(terminalPutName({ name: "bad\x00name\n.jpg", type: "image/jpeg" })).toBe("badname.jpg");
    expect(terminalPutName({ name: "bad\u0085name.txt", type: "text/plain" })).toBe("badname.txt");
    expect(terminalPutName({ name: "...", type: "image/webp" })).toBe("paste.webp");
    const longName = `${"a".repeat(300)}.png`;
    const trimmed = terminalPutName({ name: longName, type: "image/png" });
    expect(new TextEncoder().encode(trimmed).length).toBeLessThanOrEqual(TERMINAL_MAX_FILE_NAME);
    expect(trimmed.endsWith(".png")).toBe(true);
  });
});
