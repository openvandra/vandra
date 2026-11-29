import { describe, expect, it } from "vitest";
import { type WebView, webviewBridge } from "./webviewBridge.ts";

function fakeView() {
  const sent: string[] = [];
  let listener: ((event: { data: unknown }) => void) | undefined;
  const view: WebView = {
    postMessage: (m) => sent.push(m),
    addEventListener: (_, l) => {
      listener = l;
    },
  };
  return { view, sent, answer: (data: unknown) => listener?.({ data }) };
}

describe("webviewBridge", () => {
  it("resolves each request with its own answer, and ignores the rest", async () => {
    const { view, sent, answer } = fakeView();
    const bridge = webviewBridge(view);
    const a = bridge.postMessage({ kind: "deviceKey" });
    const b = bridge.postMessage({ kind: "setupName" });
    const [ra, rb] = sent.map((m) => JSON.parse(m) as { id: number; kind: string });
    expect(ra?.kind).toBe("deviceKey");
    answer(sent[0]); // the request itself, echoed
    answer("not json");
    answer(JSON.stringify({ reply: rb?.id, error: "not allowed" }));
    answer(JSON.stringify({ reply: ra?.id, value: { key: 1 } }));
    await expect(a).resolves.toEqual({ key: 1 });
    await expect(b).rejects.toThrow("not allowed");
  });

  it("refuses requests past its bound rather than keeping them", async () => {
    const { view } = fakeView();
    const bridge = webviewBridge(view);
    for (let i = 0; i < 64; i++) void bridge.postMessage({ kind: "setupWait" });
    await expect(bridge.postMessage({ kind: "setupWait" })).rejects.toThrow();
  });
});
