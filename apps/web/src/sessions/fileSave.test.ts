import { afterEach, expect, it, vi } from "vitest";
import { saveFile } from "./fileSave.ts";

const origWindow = globalThis.window;
const origDocument = globalThis.document;

afterEach(() => {
  vi.restoreAllMocks();
  Object.defineProperty(globalThis, "window", { value: origWindow, configurable: true });
  Object.defineProperty(globalThis, "document", { value: origDocument, configurable: true });
});

it("buffers and downloads a file within the memory cap when no save picker exists", async () => {
  const clicked: { href: string; download: string }[] = [];
  const fakeWindow = { top: undefined as unknown };
  fakeWindow.top = fakeWindow;
  Object.defineProperty(globalThis, "window", { value: fakeWindow, configurable: true });
  Object.defineProperty(globalThis, "document", {
    value: {
      createElement: () => ({
        href: "",
        download: "",
        rel: "",
        click() {
          clicked.push({ href: this.href, download: this.download });
        },
        remove() {},
      }),
      body: { append() {} },
    },
    configurable: true,
  });
  vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:saved-1");
  vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});

  const sink = await saveFile("report.bin", { maxBytes: 16 });
  expect(sink).toBeDefined();
  await sink!.write(new Uint8Array([1, 2, 3, 4]));
  await sink!.write(new Uint8Array([5, 6, 7, 8]));
  await sink!.close();
  expect(clicked).toEqual([{ href: "blob:saved-1", download: "report.bin" }]);
});

it("rejects in-memory buffering once bytes exceed the cap without a save picker", async () => {
  const fakeWindow = { top: undefined as unknown };
  fakeWindow.top = fakeWindow;
  Object.defineProperty(globalThis, "window", { value: fakeWindow, configurable: true });

  const sink = await saveFile("huge.bin", { maxBytes: 8 });
  expect(sink).toBeDefined();
  await sink!.write(new Uint8Array(6));
  await expect(sink!.write(new Uint8Array(4))).rejects.toThrow(/too large/);
});
