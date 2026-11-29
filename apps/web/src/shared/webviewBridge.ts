// The Windows app's bridge: WebView2 passes strings each way, so a
// request carries an id that its answer names.

// WebView is the part of WebView2's `chrome.webview` the bridge uses.
export interface WebView {
  postMessage(message: string): void;
  addEventListener(type: "message", listener: (event: { data: unknown }) => void): void;
}

// Answer is the app's reply to request id: its value, or why it failed.
interface Answer {
  reply: number;
  value?: unknown;
  error?: string;
}

// maxWaiting bounds the requests waiting for an answer.
const maxWaiting = 64;

// webviewBridge asks the app through view, as the macOS app's bridge does.
export function webviewBridge(view: WebView) {
  let next = 0;
  const waiting = new Map<number, { resolve: (v: unknown) => void; reject: (e: Error) => void }>();
  view.addEventListener("message", ({ data }) => {
    if (typeof data !== "string") return;
    let answer: Answer;
    try {
      answer = JSON.parse(data) as Answer;
    } catch {
      return;
    }
    const w = typeof answer?.reply === "number" ? waiting.get(answer.reply) : undefined;
    if (!w) return;
    waiting.delete(answer.reply);
    if (typeof answer.error === "string") w.reject(new Error(answer.error));
    else w.resolve(answer.value ?? null);
  });
  return {
    postMessage(request: { kind: string } & Record<string, string>): Promise<unknown> {
      if (waiting.size >= maxWaiting) return Promise.reject(new Error("too many requests"));
      const id = ++next;
      return new Promise((resolve, reject) => {
        waiting.set(id, { resolve, reject });
        view.postMessage(JSON.stringify({ ...request, id }));
      });
    },
  };
}
