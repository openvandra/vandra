import { afterEach, expect, it, vi } from "vitest";
import { saveFile } from "./fileSave.ts";

vi.mock("../shared/shell.ts", () => ({
  appSaveFile: () => nativeSave,
  shellReplies: () => undefined,
}));
let nativeSave: ((url: string, name: string) => Promise<void>) | undefined;

afterEach(() => {
  nativeSave = undefined;
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("hands the completed bytes and original name to the Mac and releases the blob after saving", async () => {
  vi.stubGlobal("window", {});
  let blob!: Blob;
  const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
  vi.spyOn(URL, "createObjectURL").mockImplementation((value) => {
    blob = value as Blob;
    return "blob:synthetic";
  });
  nativeSave = vi.fn(async (url, name) => {
    expect(url).toBe("blob:synthetic");
    expect(name).toBe("app.json");
    expect(await blob.text()).toBe('{"synthetic":true}');
    expect(blob.type).toBe("application/octet-stream");
    expect(revoke).not.toHaveBeenCalled();
  });
  const sink = (await saveFile("app.json"))!;
  await sink.write(new TextEncoder().encode('{"synthetic":'));
  await sink.write(new TextEncoder().encode("true}"));
  await sink.close();
  expect(nativeSave).toHaveBeenCalledOnce();
  expect(revoke).toHaveBeenCalledWith("blob:synthetic");
});

it("propagates native save failures and releases their blobs", async () => {
  vi.stubGlobal("window", {});
  vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:synthetic");
  const revoke = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
  nativeSave = async () => {
    throw new Error("disk full");
  };
  const sink = (await saveFile("synthetic.pem"))!;
  await sink.write(new Uint8Array([1, 2]));
  await expect(sink.close()).rejects.toThrow("disk full");
  expect(revoke).toHaveBeenCalledWith("blob:synthetic");
});

it("opens the browser picker synchronously and respects cancellation", async () => {
  const page = {};
  vi.stubGlobal("window", page);
  Object.assign(page, { top: page });
  const picker = vi.fn().mockRejectedValue(new DOMException("cancelled", "AbortError"));
  vi.stubGlobal("showSaveFilePicker", picker);
  const saving = saveFile("app.json");
  expect(picker).toHaveBeenCalledWith({ suggestedName: "app.json" });
  expect(await saving).toBeUndefined();
});

it("buffers and downloads a file within the memory cap when no save picker exists", async () => {
  const clicked: { href: string; download: string }[] = [];
  const fakeWindow = { top: undefined as unknown };
  fakeWindow.top = fakeWindow;
  vi.stubGlobal("window", fakeWindow);
  vi.stubGlobal("document", {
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
  vi.stubGlobal("window", fakeWindow);

  const sink = await saveFile("huge.bin", { maxBytes: 8 });
  expect(sink).toBeDefined();
  await sink!.write(new Uint8Array(6));
  await expect(sink!.write(new Uint8Array(4))).rejects.toThrow(/too large/);
});
