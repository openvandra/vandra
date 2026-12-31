import { expect, test } from "nsh/test";
import {
  clampCellPixels,
  isFocusReport,
  isTerminalAutoReply,
  sameDisplayFacts,
  TERMINAL_MAX_CELL_PIXELS,
  TERMINAL_MAX_FILE_NAME,
  terminalDisplayColors,
  terminalExitStatus,
  terminalPutName,
} from "./terminalProtocol.ts";

test("terminalDisplayColors returns #rrggbb theme colors for light and dark", () => {
  for (const scheme of ["light", "dark"] as const) {
    const colors = terminalDisplayColors(scheme);
    expect(colors.fg).toMatch(/^#[0-9a-f]{6}$/);
    expect(colors.bg).toMatch(/^#[0-9a-f]{6}$/);
    expect(colors.cursor).toMatch(/^#[0-9a-f]{6}$/);
    expect(colors.fg).not.toBe(colors.bg);
  }
  expect(terminalDisplayColors("light").bg).toBe("#ffffff");
  expect(terminalDisplayColors("dark").bg).toBe("#141414");
});

test("clampCellPixels bounds and rounds display cell dimensions", () => {
  expect(clampCellPixels(7.8, 18)).toEqual({ cellWidth: 8, cellHeight: 18 });
  expect(clampCellPixels(0, 18)).toEqual({ cellWidth: 0, cellHeight: 0 });
  expect(clampCellPixels(2000, 1500)).toEqual({
    cellWidth: TERMINAL_MAX_CELL_PIXELS,
    cellHeight: TERMINAL_MAX_CELL_PIXELS,
  });
  expect(
    sameDisplayFacts(
      { fg: "#171717", bg: "#ffffff", cursor: "#171717", cellWidth: 8, cellHeight: 18 },
      { fg: "#171717", bg: "#ffffff", cursor: "#171717", cellWidth: 8, cellHeight: 18 },
    ),
  ).toBe(true);
});

test("isTerminalAutoReply classifies terminal query replies and excludes user keys", () => {
  expect(isTerminalAutoReply("\x1b[?62;22c")).toBe(true);
  expect(isTerminalAutoReply("\x1b[>0;276;0c")).toBe(true);
  expect(isTerminalAutoReply("\x1b[0n")).toBe(true);
  expect(isTerminalAutoReply("\x1b[12;34R")).toBe(true);
  expect(isTerminalAutoReply("\x1b[?2004;1$y")).toBe(true);
  expect(isTerminalAutoReply("\x1b]10;rgb:ffff/ffff/ffff\x07")).toBe(true);
  expect(isTerminalAutoReply("\x1b]11;rgb:0000/0000/0000\x1b\\")).toBe(true);
  expect(isTerminalAutoReply("\x1b[I")).toBe(true);
  expect(isTerminalAutoReply("\x1b[O")).toBe(true);
  expect(isFocusReport("\x1b[I")).toBe(true);
  expect(isFocusReport("\x1b[O")).toBe(true);
  expect(isFocusReport("\x1b[A")).toBe(false);

  expect(isTerminalAutoReply("hello")).toBe(false);
  expect(isTerminalAutoReply("\x1b[A")).toBe(false);
  expect(isTerminalAutoReply("\x1b[200~pasted\x1b[201~")).toBe(false);
});

test("terminalExitStatus maps structured exit, kill, signal, and disconnect reasons", () => {
  expect(terminalExitStatus("exited", 0, true)).toEqual({ key: "command.exited" });
  expect(terminalExitStatus("exited", 2, true)).toEqual({
    key: "terminal.exitedCode",
    params: { code: 2 },
  });
  expect(terminalExitStatus("killed", undefined, true)).toEqual({ key: "terminal.killed" });
  expect(terminalExitStatus("signaled", undefined, true, 15)).toEqual({
    key: "terminal.signaledNum",
    params: { signal: 15 },
  });
  expect(terminalExitStatus("signaled", undefined, true)).toEqual({ key: "terminal.signaled" });
  expect(terminalExitStatus("holder_lost", undefined, true)).toEqual({
    key: "terminal.disconnected",
  });
  expect(terminalExitStatus("", undefined, true)).toEqual({ key: "command.exited" });
  expect(terminalExitStatus("", undefined, false)).toEqual({ key: "terminal.closed" });
});

test("terminalPutName sanitizes paths, control characters, and overlong names", () => {
  expect(terminalPutName({ name: "/tmp/dir/shot.png", type: "image/png" })).toBe("shot.png");
  expect(terminalPutName({ name: "..hidden\x00\n.txt" })).toBe("hidden.txt");
  expect(terminalPutName({ name: "", type: "image/png" })).toBe("paste.png");
  const long = `${"a".repeat(300)}.png`;
  const trimmed = terminalPutName({ name: long });
  expect(new TextEncoder().encode(trimmed).length).toBeLessThanOrEqual(TERMINAL_MAX_FILE_NAME);
  expect(trimmed.endsWith(".png")).toBe(true);
});
