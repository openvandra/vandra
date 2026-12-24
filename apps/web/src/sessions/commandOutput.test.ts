import { create } from "@bufbuild/protobuf";
import { CommandOutputSchema, TaskStatus } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { followed, maxShown, outcome } from "./commandOutput.ts";

const bytes = (s: string) => new TextEncoder().encode(s);
const msg = (output: Uint8Array, more: Partial<Parameters<typeof create>[1]> = {}) =>
  create(CommandOutputSchema, { command: "make", output, ...more });

describe("followed", () => {
  it("adds what comes after, a character split across messages whole", () => {
    const e = bytes("é\n");
    let f = followed(undefined, msg(bytes("a"), { restart: true }));
    f = followed(f, msg(e.slice(0, 1)));
    f = followed(f, msg(e.slice(1)));
    expect(f.text).toBe("aé\n");
  });

  it("drops stop permission as soon as a live run is no longer offered", () => {
    const first = followed(undefined, msg(bytes(""), { stopRun: "run1" }));
    expect(first.stopRun).toBe("run1");
    expect(followed(first, msg(bytes(""))).stopRun).toBeUndefined();
    expect(
      followed(first, msg(bytes(""), { stopRun: "run1", ended: true })).stopRun,
    ).toBeUndefined();
  });

  it("starts again where the Node does", () => {
    let f = followed(undefined, msg(bytes("old\n"), { restart: true }));
    f = followed(f, msg(bytes("new\n"), { restart: true, truncated: true }));
    expect(f.text).toBe("new\n");
    expect(f.truncated).toBe(true);
  });

  it("keeps the last lines within the bound", () => {
    const line = `${"x".repeat(99)}\n`;
    let f = followed(undefined, msg(bytes(line), { restart: true }));
    for (let i = 0; i < (maxShown / line.length) * 2; i++) f = followed(f, msg(bytes(line)));
    expect(f.text.length).toBeLessThanOrEqual(maxShown);
    expect(f.text.startsWith("x")).toBe(true);
    expect(f.truncated).toBe(true);
  });

  it("tells a command that exited non-zero from one that did not", () => {
    const ended = { ended: true, status: TaskStatus.COMPLETED };
    expect(outcome(followed(undefined, msg(bytes(""), { ...ended, exitCode: 2 })))).toBe("failed");
    expect(outcome(followed(undefined, msg(bytes(""), { ...ended, exitCode: 0 })))).toBe("exited");
    expect(outcome(followed(undefined, msg(bytes(""), { ended: true })))).toBe("ended");
  });
});
