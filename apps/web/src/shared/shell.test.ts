import { afterEach, describe, expect, it, vi } from "vitest";
import { masking } from "./masking.ts";
import {
  askToNotify,
  deviceKey,
  firstLaunch,
  LocalNetworkDenied,
  notify,
  reportView,
  shellBarMessages,
  shellDeviceName,
  shellDiscovery,
  shellPairing,
} from "./shell.ts";

afterEach(() => {
  masking.set(false);
  vi.unstubAllGlobals();
});

describe("shell bridge", () => {
  it("recovers the bar edge after its unsolicited message was missed", () => {
    let listener: ((event: { source: unknown; data: string }) => void) | undefined;
    const edge = JSON.stringify({ kind: "verticalBar", edge: "trailing" });
    const received = vi.fn();
    const postMessage = vi.fn(() => listener?.({ source: window, data: edge }));
    const removeEventListener = vi.fn();
    vi.stubGlobal("window", {
      webkit: { messageHandlers: { vandraShell: { postMessage } } },
      addEventListener: (_type: string, heard: typeof listener) => {
        listener = heard;
      },
      removeEventListener,
    });
    const stop = shellBarMessages(received);
    expect(postMessage).toHaveBeenCalledWith({ kind: "bar", do: "read" });
    expect(received).toHaveBeenCalledWith(edge);
    stop?.();
    expect(removeEventListener).toHaveBeenCalledWith("message", listener);
  });

  it("does not request an iOS bar in a browser", () => {
    vi.stubGlobal("window", {});
    expect(shellBarMessages(vi.fn())).toBeUndefined();
  });

  it("prefills setup from the shell and passes the chosen name when starting", async () => {
    const postMessage = vi.fn(async ({ kind }: { kind: string }) =>
      kind === "setupName" ? "Avery Chen" : null,
    );
    vi.stubGlobal("window", { webkit: { messageHandlers: { vandra: { postMessage } } } });
    expect(await firstLaunch.name()).toBe("Avery Chen");
    await firstLaunch.start("Avery's Network");
    expect(postMessage.mock.calls).toEqual([
      [{ kind: "setupName" }],
      [{ kind: "setupStart", name: "Avery's Network" }],
    ]);
    vi.stubGlobal("window", {});
    expect(await firstLaunch.name()).toBe("");
  });

  it("tells a join kept off the local network from one that failed", async () => {
    const postMessage = vi.fn(async ({ link }: { link: string }) => {
      throw new Error(link.includes("10.0.0.2") ? "local network denied" : "connection refused");
    });
    vi.stubGlobal("window", { webkit: { messageHandlers: { vandra: { postMessage } } } });
    await expect(firstLaunch.join("http://10.0.0.2:7878/#/networks/x")).rejects.toBeInstanceOf(
      LocalNetworkDenied,
    );
    const other = firstLaunch.join("http://10.0.0.3:7878/#/networks/x");
    await expect(other).rejects.toThrow("connection refused");
    await expect(other).rejects.not.toBeInstanceOf(LocalNetworkDenied);
  });

  it("waits for the Node's readiness separately from opening its workspace", async () => {
    let ready!: () => void;
    const nodeReady = new Promise<void>((resolve) => {
      ready = resolve;
    });
    const postMessage = vi.fn(({ kind }: { kind: string }) =>
      kind === "setupNode" ? nodeReady : Promise.resolve(),
    );
    vi.stubGlobal("window", { webkit: { messageHandlers: { vandra: { postMessage } } } });
    await firstLaunch.start("Test Network");
    let settled = false;
    const waiting = firstLaunch.node().then(() => {
      settled = true;
    });
    await Promise.resolve();
    expect(settled).toBe(false);
    expect(postMessage).not.toHaveBeenCalledWith({ kind: "setupOpen" });
    ready();
    await waiting;
    expect(settled).toBe(true);
    await firstLaunch.open();
    expect(postMessage).toHaveBeenLastCalledWith({ kind: "setupOpen" });
  });

  it("reports views only to the iOS shell handler", () => {
    const postMessage = vi.fn();
    const mac = vi.fn();
    vi.stubGlobal("window", {
      webkit: { messageHandlers: { vandraShell: { postMessage }, vandra: { postMessage: mac } } },
    });
    reportView("setup");
    reportView("workspace");
    expect(postMessage.mock.calls).toEqual([
      [{ kind: "view", view: "setup" }],
      [{ kind: "view", view: "workspace" }],
    ]);
    expect(mac).not.toHaveBeenCalled();
  });

  it("reports views to the Android shell as the strings it takes", () => {
    const postMessage = vi.fn();
    vi.stubGlobal("window", { vandraShell: { postMessage } });
    reportView("workspace");
    expect(postMessage).toHaveBeenCalledWith('{"kind":"view","view":"workspace"}');
  });

  it("asks the iOS or Android shell to pair, and nothing in a browser or the macOS app", () => {
    const ios = vi.fn();
    const android = vi.fn();
    const mac = vi.fn();
    vi.stubGlobal("window", { webkit: { messageHandlers: { vandraShell: { postMessage: ios } } } });
    shellPairing()?.("scan");
    vi.stubGlobal("window", { vandraShell: { postMessage: android } });
    shellPairing()?.("paste");
    expect(ios).toHaveBeenCalledWith({ kind: "pair", how: "scan" });
    expect(android).toHaveBeenCalledWith('{"kind":"pair","how":"paste"}');
    for (const window of [{}, { webkit: { messageHandlers: { vandra: { postMessage: mac } } } }]) {
      vi.stubGlobal("window", window);
      expect(shellPairing()).toBeUndefined();
    }
  });

  it("has the Android app look for Nodes only while asked, hearing only its lists", () => {
    const postMessage = vi.fn();
    const listeners = new Set<(event: MessageEvent) => void>();
    vi.stubGlobal("window", {
      vandraShell: {
        postMessage,
        addEventListener: (_: string, l: (event: MessageEvent) => void) => listeners.add(l),
        removeEventListener: (_: string, l: (event: MessageEvent) => void) => listeners.delete(l),
      },
    });
    const found = vi.fn();
    const stop = shellDiscovery(found);
    const say = (data: unknown) => {
      for (const l of listeners) l({ data } as MessageEvent);
    };
    say('{"kind":"nearby","nodes":[1]}');
    say("not json");
    say('{"kind":"other","nodes":[2]}');
    say({ kind: "nearby", nodes: [3] });
    stop?.();
    say('{"kind":"nearby","nodes":[4]}');
    expect(found.mock.calls).toEqual([[[1]]]);
    expect(postMessage.mock.calls).toEqual([
      ['{"kind":"discover","on":true}'],
      ['{"kind":"discover","on":false}'],
    ]);
    vi.stubGlobal("window", {});
    expect(shellDiscovery(found)).toBeUndefined();
  });

  it("hears the iOS app's lists only as it posts them to the page's own window", () => {
    const postMessage = vi.fn();
    const listeners = new Set<(event: MessageEvent) => void>();
    const page = {
      webkit: { messageHandlers: { vandraShell: { postMessage } } },
      addEventListener: (_: string, l: (event: MessageEvent) => void) => listeners.add(l),
      removeEventListener: (_: string, l: (event: MessageEvent) => void) => listeners.delete(l),
    };
    vi.stubGlobal("window", page);
    const found = vi.fn();
    const stop = shellDiscovery(found);
    const say = (data: unknown, source: unknown = page) => {
      for (const l of listeners) l({ data, source } as MessageEvent);
    };
    say('{"kind":"nearby","nodes":[1]}');
    say('{"kind":"nearby","nodes":[2]}', {});
    stop?.();
    say('{"kind":"nearby","nodes":[3]}');
    expect(found.mock.calls).toEqual([[[1]]]);
    expect(postMessage.mock.calls).toEqual([
      [{ kind: "discover", on: true }],
      [{ kind: "discover", on: false }],
    ]);
  });

  it("pairs under the name the phone app gives, if the Node would take it", () => {
    for (const [given, name] of [
      [" acme F100 ", "acme F100"],
      ["", undefined],
      ["a".repeat(65), undefined],
      ["a\u0007b", undefined],
      [42, undefined],
      [undefined, undefined],
    ] as const) {
      vi.stubGlobal("window", { vandraDevice: given });
      expect(shellDeviceName()).toBe(name);
    }
  });

  it("ignores view reports without a shell handler", () => {
    const mac = vi.fn();
    for (const window of [
      {},
      { webkit: {} },
      { webkit: { messageHandlers: { vandra: { postMessage: mac } } } },
    ]) {
      vi.stubGlobal("window", window);
      expect(() => reportView("workspace")).not.toThrow();
    }
    expect(mac).not.toHaveBeenCalled();
  });

  it("does not treat the iOS shell as the macOS bridge", async () => {
    const postMessage = vi.fn();
    vi.stubGlobal("window", { webkit: { messageHandlers: { vandraShell: { postMessage } } } });
    expect(await deviceKey()).toBeUndefined();
    expect(postMessage).not.toHaveBeenCalled();
  });

  it("is absent in a browser", async () => {
    vi.stubGlobal("window", {});
    expect(await deviceKey()).toBeUndefined();
  });

  it("returns the app identity, and undefined when none is provided", async () => {
    let answer: unknown = { pkcs8: "synthetic" };
    const postMessage = vi.fn(async () => answer);
    vi.stubGlobal("window", { webkit: { messageHandlers: { vandra: { postMessage } } } });
    expect(await deviceKey()).toEqual(answer);
    expect(postMessage).toHaveBeenCalledWith({ kind: "deviceKey" });
    answer = null;
    expect(await deviceKey()).toBeUndefined();
  });
});

describe("browser notifications", () => {
  it("keeps a masked failure notification actionable without sending raw text", () => {
    const postMessage = vi.fn(async () => {});
    vi.stubGlobal("window", { webkit: { messageHandlers: { vandra: { postMessage } } } });
    masking.set(true);
    notify("Private session", "Unknown machine orchard", "#/devices");
    expect(postMessage).toHaveBeenCalledWith({
      kind: "notify",
      title: "***",
      body: "***",
      target: "#/devices",
    });
  });

  it("skips unavailable notifications", () => {
    vi.stubGlobal("window", {});
    vi.stubGlobal("Notification", undefined);
    expect(() => notify("Title", "Body", "#/devices")).not.toThrow();
    expect(() => askToNotify()).not.toThrow();
  });

  it("skips notifications and permission requests on insecure origins", () => {
    vi.stubGlobal("window", {});
    vi.stubGlobal("isSecureContext", false);
    const notification = vi.fn();
    const requestPermission = vi.fn();
    vi.stubGlobal(
      "Notification",
      Object.assign(notification, {
        permission: "granted",
        requestPermission,
      }),
    );
    notify("Title", "Body", "#/devices");
    Object.assign(Notification, { permission: "default" });
    askToNotify();
    expect(notification).not.toHaveBeenCalled();
    expect(requestPermission).not.toHaveBeenCalled();
  });

  it("shows allowed notifications and asks permission in a secure context", () => {
    vi.stubGlobal("window", {});
    vi.stubGlobal("isSecureContext", true);
    const notification = vi.fn(
      class {
        close = vi.fn();
      },
    );
    const requestPermission = vi.fn().mockResolvedValue("granted");
    vi.stubGlobal(
      "Notification",
      Object.assign(notification, {
        permission: "granted",
        requestPermission,
      }),
    );
    notify("Title", "Body", "#/devices");
    expect(notification).toHaveBeenCalledWith("Title", { body: "Body", tag: "#/devices" });
    Object.assign(Notification, { permission: "default" });
    askToNotify();
    expect(requestPermission).toHaveBeenCalledOnce();
  });

  it("shows a notice from a service worker where the page may not", async () => {
    vi.stubGlobal("window", {});
    vi.stubGlobal("isSecureContext", true);
    vi.stubGlobal("document", { baseURI: "https://relay.example/" });
    vi.stubGlobal(
      "Notification",
      Object.assign(
        vi.fn(() => {
          throw new TypeError("Illegal constructor");
        }),
        { permission: "granted" },
      ),
    );
    const showNotification = vi.fn(async () => {});
    const register = vi.fn(async () => ({}));
    vi.stubGlobal("navigator", {
      serviceWorker: {
        register,
        ready: Promise.resolve({ showNotification }),
        addEventListener: vi.fn(),
      },
    });
    expect(() => notify("Title", "Body", "#/devices")).not.toThrow();
    await vi.waitFor(() => expect(showNotification).toHaveBeenCalledOnce());
    expect(register).toHaveBeenCalledWith(new URL("https://relay.example/notify-worker.js"));
    expect(showNotification).toHaveBeenCalledWith("Title", {
      body: "Body",
      tag: "#/devices",
      data: { target: "#/devices" },
    });
  });
});
