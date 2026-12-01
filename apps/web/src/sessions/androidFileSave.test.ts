import { afterEach, expect, it, vi } from "vitest";
import { androidFileSave } from "./androidFileSave.ts";

const listeners = new Set<(json: string) => void>();
vi.mock("../shared/shell.ts", () => ({
  shellReplies: () => (f: (json: string) => void) => {
    listeners.add(f);
    return () => listeners.delete(f);
  },
}));
afterEach(() => {
  listeners.clear();
  vi.unstubAllGlobals();
});

it("sends bounded, acknowledged chunks and preserves bytes in Downloads", async () => {
  const received: number[] = [];
  const ops: string[] = [];
  vi.stubGlobal("window", {
    vandraShell: {
      postMessage: (json: string) => {
        const m = JSON.parse(json);
        ops.push(m.op);
        if (m.op === "start") expect(m.data).toBe("synthetic.pem");
        if (m.op === "write") {
          expect(m.data.length).toBeLessThanOrEqual(65_536);
          received.push(...Uint8Array.from(atob(m.data), (c) => c.charCodeAt(0)));
        }
        queueMicrotask(() => {
          for (const f of listeners) f(JSON.stringify({ kind: "file", id: m.id }));
        });
      },
    },
  });
  const bytes = Uint8Array.from({ length: 100_000 }, (_, n) => n % 256);
  const sink = (await androidFileSave("synthetic.pem"))!;
  await sink.write(bytes);
  await sink.close();
  expect(new Uint8Array(received)).toEqual(bytes);
  expect(ops).toEqual(["start", "write", "write", "write", "close"]);
  expect(listeners.size).toBe(0);
});

it("reports a failed write and can discard the pending file", async () => {
  const ops: string[] = [];
  vi.stubGlobal("window", {
    vandraShell: {
      postMessage: (json: string) => {
        const m = JSON.parse(json);
        ops.push(m.op);
        queueMicrotask(() => {
          for (const f of listeners)
            f(
              JSON.stringify({
                kind: "file",
                id: m.id,
                ...(m.op === "write" ? { error: "disk full" } : {}),
              }),
            );
        });
      },
    },
  });
  const sink = (await androidFileSave("app.json"))!;
  await expect(sink.write(new Uint8Array([1]))).rejects.toThrow("disk full");
  await sink.abort();
  expect(ops).toEqual(["start", "write", "abort"]);
  expect(listeners.size).toBe(0);
});

it("bounds a missing shell reply and removes its listener", async () => {
  vi.useFakeTimers();
  try {
    vi.stubGlobal("window", { vandraShell: { postMessage: () => {} } });
    const saving = androidFileSave("app.json");
    const failed = expect(saving).rejects.toThrow("file save timed out");
    await vi.advanceTimersByTimeAsync(30_000);
    await failed;
    expect(listeners.size).toBe(0);
  } finally {
    vi.useRealTimers();
  }
});
