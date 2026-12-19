import type { ErrorSource } from "./diagnosticErrors.ts";
import { pageDiagnostics } from "./diagnostics.ts";
import { isImportFailure, recoverImport } from "./importRecovery.ts";
import { privateText } from "./masking.ts";
import { type WebView, webviewBridge } from "./webviewBridge.ts";

// The macOS or Windows app's bridge to what only the OS can do. Absent in
// a browser.
interface Bridge {
  postMessage(request: { kind: string } & Record<string, string>): Promise<unknown>;
}

declare global {
  interface Window {
    webkit?: {
      messageHandlers?: {
        vandra?: Bridge;
        vandraShell?: { postMessage(request: ShellRequest): void };
      };
    };
    // The Android shell's, which takes a string and answers with one.
    vandraShell?: {
      postMessage(message: string): void;
      addEventListener?(type: "message", listener: (event: MessageEvent) => void): void;
      removeEventListener?(type: "message", listener: (event: MessageEvent) => void): void;
    };
    // WebView2's, in the Windows app.
    chrome?: { webview?: WebView };
    // What the iOS or Android app calls the phone it runs on.
    vandraDevice?: unknown;
    // The Android shell's own version, set where it installs its updates.
    vandraApp?: unknown;
  }
}

const macBridge = (): Bridge | undefined => window.webkit?.messageHandlers?.vandra;

let windowsBridge: Bridge | undefined;

const bridge = (): Bridge | undefined => {
  const mac = macBridge();
  if (mac) return mac;
  const view = window.chrome?.webview;
  if (view && !windowsBridge) windowsBridge = webviewBridge(view);
  return windowsBridge;
};

// What the page asks of the iOS or Android shell.
type ShellRequest =
  | { kind: "view"; view: "workspace" | "setup" }
  | { kind: "pair"; how: "scan" | "paste" }
  | { kind: "discover"; on: boolean }
  | { kind: "app"; do: "check" | "install" }
  | { kind: "bar"; state: string }
  | { kind: "bar"; do: "read" };

const iosShell = () => window.webkit?.messageHandlers?.vandraShell;

// The iOS shell takes the request as it is, the Android shell as a string.
function tellShell(request: ShellRequest) {
  iosShell()?.postMessage(request);
  window.vandraShell?.postMessage(JSON.stringify(request));
}

// reportView tells the iOS or Android shell whether the workspace shows, so
// it can hide its own bar. Its handler is not the macOS bridge.
export function reportView(view: "workspace" | "setup") {
  tellShell({ kind: "view", view });
}

// reportBar tells the iOS app what its vertical bar shows, as JSON
// (shellBar.ts's BarState).
export function reportBar(state: string) {
  tellShell({ kind: "bar", state });
}

// Subscribe before asking: the main module can load after the shell's
// navigation-finished notification, including after a page reload.
export function shellBarMessages(onData: (data: string) => void): (() => void) | undefined {
  if (!iosShell()) return undefined;
  const stop = shellReplies()?.(onData);
  iosShell()?.postMessage({ kind: "bar", do: "read" });
  return stop;
}

// shellDiscovery has the iOS or Android app look for Nodes on the local
// network until the returned stop is called, telling onFound each list it
// has, as sent; undefined where the app cannot.
export function shellDiscovery(onFound: (nodes: unknown) => void): (() => void) | undefined {
  const replies = shellReplies();
  if (!replies) return undefined;
  const stopHearing = replies((data) => {
    try {
      const body = JSON.parse(data) as { kind?: unknown; nodes?: unknown };
      if (body.kind === "nearby") onFound(body.nodes);
    } catch {
      // The shell sends only JSON; anything else is not for this.
    }
  });
  tellShell({ kind: "discover", on: true });
  return () => {
    stopHearing();
    tellShell({ kind: "discover", on: false });
  };
}

// shellReplies listens for what the app sends the page, as strings, until
// the returned stop is called: the Android app on its bridge, the iOS app
// by posting to the page's own window. Undefined in a browser.
export function shellReplies(): ((onData: (data: string) => void) => () => void) | undefined {
  const shell = window.vandraShell;
  if (shell?.addEventListener && shell.removeEventListener) {
    return (onData) => {
      const heard = (event: MessageEvent) => {
        if (typeof event.data === "string") onData(event.data);
      };
      shell.addEventListener?.("message", heard);
      return () => shell.removeEventListener?.("message", heard);
    };
  }
  if (!iosShell()) return undefined;
  return (onData) => {
    const heard = (event: MessageEvent) => {
      if (event.source === window && typeof event.data === "string") onData(event.data);
    };
    window.addEventListener("message", heard);
    return () => window.removeEventListener("message", heard);
  };
}

// ShellAppUpdate is what the Android shell says of its own update as it
// checks for one and installs it: idle before a check; current when none is
// newer; available, then downloading, then ready once the installer opens;
// error with why it failed.
export interface ShellAppUpdate {
  state: "checking" | "current" | "available" | "downloading" | "ready" | "error";
  // installed is the version the shell runs; available the newer one.
  installed: string;
  available?: string;
  // notes is where the newer version is described.
  notes?: string;
  error?: string;
}

// shellApp drives the Android shell's own update: the version it runs, and
// a way to watch its state, check for a newer apk, and install it. Undefined
// where the shell installs no updates: a browser, iOS, or an older Android
// shell that does not announce its version.
export function shellApp():
  | {
      installed: string;
      watch: (onState: (update: ShellAppUpdate) => void) => () => void;
      check: () => void;
      install: () => void;
    }
  | undefined {
  const app = window.vandraApp;
  const shell = window.vandraShell;
  if (
    !app ||
    typeof app !== "object" ||
    typeof (app as { version?: unknown }).version !== "string" ||
    !shell?.addEventListener ||
    !shell.removeEventListener
  )
    return undefined;
  const installed = (app as { version: string }).version;
  return {
    installed,
    watch: (onState) => {
      const heard = (event: MessageEvent) => {
        if (typeof event.data !== "string") return;
        try {
          const body = JSON.parse(event.data) as {
            kind?: unknown;
            state?: unknown;
          } & Partial<ShellAppUpdate>;
          if (body.kind === "app" && typeof body.state === "string")
            onState({ ...body, installed } as ShellAppUpdate);
        } catch {
          // The shell sends only JSON; anything else is not for this.
        }
      };
      shell.addEventListener?.("message", heard);
      return () => shell.removeEventListener?.("message", heard);
    },
    check: () => tellShell({ kind: "app", do: "check" }),
    install: () => tellShell({ kind: "app", do: "install" }),
  };
}

// shellDeviceName is what the iOS or Android app calls its phone, to pair
// under: undefined in a browser, or if it is no name the Node would take.
export function shellDeviceName(): string | undefined {
  const name = typeof window.vandraDevice === "string" ? window.vandraDevice.trim() : "";
  return name &&
    new TextEncoder().encode(name).length <= 64 &&
    // biome-ignore lint/suspicious/noControlCharactersInRegex: they are what it rejects
    !/[\u0000-\u001f\u007f-\u009f]/.test(name)
    ? name
    : undefined;
}

// shellPairing is how the iOS or Android app pairs: by scanning a Node's
// code or pasting its link. Undefined in a browser.
export function shellPairing(): ((how: "scan" | "paste") => void) | undefined {
  if (!iosShell() && !window.vandraShell) return undefined;
  return (how) => tellShell({ kind: "pair", how });
}

// reportError keeps what went wrong in the page in the macOS app's log,
// as the page has none of its own there.
export function reportError(
  error: unknown,
  source: ErrorSource,
  componentStack = "",
  recover = recoverImport,
) {
  pageDiagnostics.error(error, source, componentStack);
  if (source === "render" && isImportFailure(error) && recover()) return;
  void bridge()
    ?.postMessage({
      kind: "pageError",
      error: (describeError(error) + componentStack).slice(0, 4000),
    })
    .catch(() => {});
}

// describeError is an error's name, message and stack, for a log.
function describeError(error: unknown): string {
  try {
    return error instanceof Error
      ? `${error.name}: ${error.message}\n${error.stack ?? ""}`
      : String(error);
  } catch {
    return "Error";
  }
}

// deviceKey is the Node-owned app identity, used only while the page is open.
export async function deviceKey(): Promise<unknown> {
  return (await bridge()?.postMessage({ kind: "deviceKey" })) ?? undefined;
}

// notify tells the reader title and body by the system's notices, the
// macOS app's or the browser's if allowed; clicked, it opens target, a
// route of the app.
export function notify(title: string, body: string, target: string) {
  title = privateText(title);
  body = privateText(body);
  const b = bridge();
  if (b) {
    void b.postMessage({ kind: "notify", title, body, target }).catch(() => {});
    return;
  }
  if (
    globalThis.isSecureContext === false ||
    typeof Notification === "undefined" ||
    Notification.permission !== "granted"
  )
    return;
  let n: Notification;
  try {
    n = new Notification(title, { body, tag: target });
  } catch {
    // Chrome on Android shows notices only from a service worker.
    void notifyByWorker(title, body, target).catch(() => {});
    return;
  }
  n.onclick = () => {
    window.focus();
    location.hash = target;
    n.close();
  };
}

const notifyWorker = "notify-worker.js";
let listening = false;

async function notifyByWorker(title: string, body: string, target: string) {
  const workers = navigator.serviceWorker;
  if (!workers) return;
  if (!listening) {
    listening = true;
    workers.addEventListener(
      "message",
      (event: MessageEvent<{ kind?: string; target?: unknown }>) => {
        if (event.data?.kind === "open" && typeof event.data.target === "string")
          location.hash = event.data.target;
      },
    );
  }
  await workers.register(new URL(notifyWorker, document.baseURI));
  const registration = await workers.ready;
  await registration.showNotification(title, { body, tag: target, data: { target } });
}

// askToNotify asks the browser, once, to allow notices; it must be called
// from what the reader did, such as sending a message. The macOS app asks
// on its own.
export function askToNotify() {
  if (
    bridge() ||
    globalThis.isSecureContext === false ||
    typeof Notification === "undefined" ||
    Notification.permission !== "default"
  )
    return;
  void Notification.requestPermission().catch(() => {});
}

// Found is a Node the macOS app found on the local network.
export interface Found {
  name: string;
  key: string;
  link: string;
  // network is the Network's id, which its Nodes share; networkName, its
  // name, where the Node says it.
  network: string;
  networkName?: string;
}

// LocalNetworkDenied is a join that could not reach a Node on the local
// network: the macOS app was not allowed onto it.
export class LocalNetworkDenied extends Error {}

// The macOS app rejects a join with this when it was not allowed onto the
// local network.
const localNetworkDenied = "local network denied";

// The macOS app's first launch: it looks for Nodes to join, starts a new
// Network, or joins one with a link and waits for it to be let in.
export const firstLaunch = {
  available: () => bridge() !== undefined,
  discover: async (): Promise<Found[]> =>
    ((await bridge()?.postMessage({ kind: "setupDiscover" })) as Found[] | null) ?? [],
  name: async (): Promise<string> =>
    ((await bridge()?.postMessage({ kind: "setupName" })) as string | null) ?? "",
  start: async (name: string) => {
    await bridge()?.postMessage({ kind: "setupStart", name });
  },
  // join resolves with the code to show once the Node asked has it.
  join: async (link: string): Promise<string> => {
    try {
      return (await bridge()?.postMessage({ kind: "setupJoin", link })) as string;
    } catch (e) {
      if (e instanceof Error && e.message === localNetworkDenied) throw new LocalNetworkDenied();
      throw e;
    }
  },
  // localNetwork opens the system settings where the app is let onto the
  // local network.
  localNetwork: async () => {
    await bridge()?.postMessage({ kind: "setupLocalNetwork" });
  },
  // joined resolves once the Node asked lets this one in.
  joined: async () => {
    await bridge()?.postMessage({ kind: "setupWait" });
  },
  // node resolves only after the local Node has published its UI address.
  node: async () => {
    await bridge()?.postMessage({ kind: "setupNode" });
  },
  open: async () => {
    await bridge()?.postMessage({ kind: "setupOpen" });
  },
  cancel: async () => {
    await bridge()?.postMessage({ kind: "setupCancel" });
  },
  // rejoin stops this machine's Node and has it join the Network link
  // invites to, dropping the one it is in: the app shows the first
  // launch's page while it joins.
  rejoin: async (link: string) => {
    await bridge()?.postMessage({ kind: "rejoin", link });
  },
};

// appPage says whether location is the app's own copy of the page, which
// it serves for the first launch: on the macOS app's scheme, or the host
// the Windows app maps to its folder.
export const appPage = (location: { protocol: string; host: string }) =>
  location.protocol === "vandra-app:" ||
  (location.protocol === "https:" && location.host === "app.vandra.example");

// computer is what the app's own computer is called: a Mac, or a PC in
// the Windows app.
export const computer = () => (window.chrome?.webview ? "PC" : "Mac");

// desktopWindow says whether the page fills the macOS app's window, which
// leaves its title bar to the page. The Windows app keeps its own.
export const desktopWindow = () => macBridge() !== undefined;

// showLocalPath has the macOS app show a path in Finder: a folder in its
// own window, anything else selected. It never opens what is there.
export async function showLocalPath(path: string): Promise<void> {
  await macBridge()?.postMessage({ kind: "showPath", path });
}

// copyFileLimit is the largest file the macOS app copies, in bytes.
export const copyFileLimit = 512 << 20;

// appCopyFile puts the file at url, a blob: URL of the page, on the macOS
// app's clipboard as a file called name, which pastes as one elsewhere.
// Undefined where only the browser's clipboard is, which holds no video.
export function appCopyFile(): ((url: string, name: string) => Promise<void>) | undefined {
  const b = macBridge();
  if (!b) return undefined;
  return async (url, name) => {
    await b.postMessage({ kind: "copyFile", url, name });
  };
}

// titlebars are what moves the window: the titlebar, or the header in its
// place where the window is as narrow as a phone.
const titlebars = "[data-slot=agent-app-titlebar], [data-slot=agent-app-header][data-mobile]";

// moveWindowByTitlebar lets the page's titlebar move the macOS app's
// window, as WebKit has no window regions: pressed outside its controls it
// drags the window, and pressed twice it zooms it. controls are what in the
// bar is pressed for itself.
export function moveWindowByTitlebar(controls: string): () => void {
  const b = macBridge();
  if (!b) return () => {};
  const pressed = (e: MouseEvent) => {
    if (e.button !== 0 || !(e.target instanceof Element)) return;
    if (!e.target.closest(titlebars) || e.target.closest(controls)) return;
    void b.postMessage({ kind: e.detail === 2 ? "zoomWindow" : "dragWindow" }).catch(() => {});
  };
  document.addEventListener("mousedown", pressed);
  return () => document.removeEventListener("mousedown", pressed);
}

// appSaveFile hands a completed blob to WebKit's download API, preserving
// its name even after the original click's activation has expired.
export function appSaveFile(): ((url: string, name: string) => Promise<void>) | undefined {
  const b = macBridge();
  if (!b) return undefined;
  return async (url, name) => {
    await b.postMessage({ kind: "saveFile", url, name });
  };
}
