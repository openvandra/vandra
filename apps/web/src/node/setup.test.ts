import { generateSealedKeypair, KeywireError } from "@openvandra/keywire";
import * as kit from "@openvandra/keywire/nodekit";
import { DOMAIN, encode, formatInvite, twinLink } from "@vandra/app";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import * as app from "./appDevice.ts";
import * as devices from "./device.ts";
import { knock, loadKept, setUp } from "./setup.ts";

vi.mock("@openvandra/keywire/nodekit", async (original) => ({
  ...(await original<typeof import("@openvandra/keywire/nodekit")>()),
  pairDevice: vi.fn(),
}));

const network = new Uint8Array(32).fill(1);
const node = new Uint8Array(32).fill(2);
const twin = twinLink(
  "https://node.example.test",
  formatInvite({
    network: encode(network),
    id: encode(new Uint8Array(16).fill(3)),
    key: encode(node),
    secret: encode(new Uint8Array(32).fill(4)),
  }),
);
const hash = twin.slice(twin.indexOf("#"));
const target = { network, key: node, name: "Node", url: "ws://node.example.test/ws" };

beforeEach(() => {
  vi.stubGlobal("window", {});
  vi.stubGlobal("navigator", { userAgent: "Browser" });
  vi.stubGlobal("location", { hash, pathname: "/", protocol: "https:", host: "node.example.test" });
  vi.stubGlobal("history", { replaceState: vi.fn() });
  vi.spyOn(app, "loadAppDevice").mockResolvedValue(undefined);
  vi.spyOn(devices, "loadDevice").mockResolvedValue(undefined);
  vi.spyOn(devices, "clearDeviceCaches").mockResolvedValue();
  vi.mocked(kit.pairDevice).mockReset();
});
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function paired() {
  const keys = await generateSealedKeypair();
  const stored = { sealed: keys.sealed, network, node, url: target.url };
  return {
    stored,
    device: kit.KeptDevice.from(
      keys.keypair,
      stored,
      [],
      kit.memoryDeviceStore(),
      Date.now(),
      DOMAIN,
    ),
  };
}

it("passes the invite secret, application data and cancellation to keywire", async () => {
  const f = await paired();
  vi.mocked(kit.pairDevice).mockResolvedValue(f.device);
  const controller = new AbortController();
  expect((await setUp(vi.fn(), controller.signal)).kind).toBe("ready");
  const [target, options] = vi.mocked(kit.pairDevice).mock.calls[0]!;
  expect(target.secret).toEqual(new Uint8Array(32).fill(4));
  expect(target).not.toHaveProperty("inviteID");
  expect(options.app).toBe("vandra");
  expect(options.signal).toBe(controller.signal);
  expect(JSON.parse(new TextDecoder().decode(target.data))).toEqual(expect.any(Object));
});

it.each([
  ["a".repeat(43), "ready"],
  ["invalid-evidence", "unpaired"],
])("shares OIDC setup and only knocks with valid evidence %s", async (evidence, kind) => {
  const f = await paired();
  vi.mocked(kit.pairDevice).mockResolvedValue(f.device);
  const receipt = "a".repeat(43);
  const verifier = "b".repeat(43);
  const page = new URL(`https://client.example.test/?oidc=${receipt}`);
  vi.stubGlobal("location", page);
  let pending: string | null = JSON.stringify({ node: "https://node.example.test", verifier });
  vi.stubGlobal("sessionStorage", {
    getItem: () => pending,
    removeItem: () => {
      pending = null;
    },
  });
  const { promise, resolve } = Promise.withResolvers<Response>();
  const fetch = vi.fn().mockReturnValue(promise);
  vi.stubGlobal("fetch", fetch);
  const first = setUp(vi.fn());
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledOnce());
  const second = setUp(vi.fn());
  resolve(
    Response.json(evidence, {
      headers: {
        "Vandra-Network": Array.from(network, (b) => b.toString(16).padStart(2, "0")).join(""),
        "Vandra-Node": Array.from(node, (b) => b.toString(16).padStart(2, "0")).join(""),
      },
    }),
  );
  const [result, repeated] = await Promise.all([first, second]);
  expect(result.kind).toBe(kind);
  expect(repeated).toEqual(result);
  expect(fetch).toHaveBeenCalledExactlyOnceWith(
    new URL(`https://node.example.test/auth/oidc/redeem?receipt=${receipt}`),
    { method: "POST", body: verifier, credentials: "omit", redirect: "error" },
  );
  if (kind === "ready") {
    expect(kit.pairDevice).toHaveBeenCalledOnce();
    const [target, options] = vi.mocked(kit.pairDevice).mock.calls[0]!;
    expect(target).toMatchObject({ url: "wss://node.example.test/ws", node });
    expect(options.onCode).toBeUndefined();
    expect(target.secret).toBeUndefined();
    expect(JSON.parse(new TextDecoder().decode(target.data))).toMatchObject({
      admission: "oidc",
      evidence: btoa(evidence),
    });
  } else {
    expect(kit.pairDevice).not.toHaveBeenCalled();
  }
});

it("asks no Node to let it in for a link with no secret until its Node is chosen", async () => {
  const knocking = twinLink(
    "http://node.example.test",
    formatInvite({
      network: encode(network),
      id: encode(new Uint8Array(16).fill(3)),
      key: encode(node),
      at: "http://node.example.test",
    }),
  );
  vi.stubGlobal("location", {
    hash: knocking.slice(knocking.indexOf("#")),
    pathname: "/",
    protocol: "http:",
    host: "node.example.test",
  });
  const phase = await setUp(vi.fn());
  expect(kit.pairDevice).not.toHaveBeenCalled();
  expect(history.replaceState).toHaveBeenCalledWith(null, "", "/");
  if (phase.kind !== "unpaired" || !phase.offered) throw new Error(phase.kind);
  expect(phase.offered).toMatchObject({ network, key: node, url: "ws://node.example.test/ws" });
  await knock(phase.offered, vi.fn());
  expect(kit.pairDevice).toHaveBeenCalledOnce();
  expect(vi.mocked(kit.pairDevice).mock.calls[0]![0]).toMatchObject({ node });
});

it("leaves setup alone when no OIDC sign-in was started in this tab", async () => {
  vi.stubGlobal("location", new URL("https://node.example.test/?oidc=failed"));
  vi.stubGlobal("sessionStorage", { getItem: () => null });
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  expect(await setUp(vi.fn())).toEqual({ kind: "unpaired" });
  expect(fetch).not.toHaveBeenCalled();
  expect(history.replaceState).not.toHaveBeenCalled();
});

it("a pairing that fails by a relay leaves the page at that relay", async () => {
  const relayed = twinLink(
    "https://page.example.test",
    formatInvite({
      network: encode(network),
      id: encode(new Uint8Array(16).fill(3)),
      key: encode(node),
      secret: encode(new Uint8Array(32).fill(4)),
      via: "wss://relay.example.test/",
      relay: encode(new Uint8Array(16).fill(5)),
    }),
  );
  vi.stubGlobal("location", {
    hash: relayed.slice(relayed.indexOf("#")),
    pathname: "/",
    protocol: "https:",
    host: "page.example.test",
  });
  vi.mocked(kit.pairDevice).mockRejectedValue(new Error("expired"));
  expect(await setUp(vi.fn())).toEqual({
    kind: "unpaired",
    error: "expired",
    relay: "wss://relay.example.test/",
  });
});

it("retries storage of the approved identity without pairing again", async () => {
  const f = await paired();
  const save = vi
    .spyOn(devices.deviceStore, "save")
    .mockRejectedValueOnce(new Error("storage full"))
    .mockResolvedValue();
  vi.mocked(kit.pairDevice).mockImplementation(async (_target, options) => {
    await options.store.save(f.stored, []);
    return f.device;
  });
  const phase = await setUp(vi.fn());
  if (phase.kind !== "save-failed") throw new Error(phase.kind);
  expect(phase.error).toBe("storage full");
  expect(await phase.retry()).toEqual({ kind: "ready", device: f.device });
  expect(save.mock.calls[0]).toEqual(save.mock.calls[1]);
  expect(kit.pairDevice).toHaveBeenCalledOnce();
});

it("shows a refused knock and wrong password through the existing phases", async () => {
  vi.mocked(kit.pairDevice).mockImplementation(async (_target, options) => {
    options.onCode?.("123456");
    throw new KeywireError("refused");
  });
  expect(await knock(target, vi.fn())).toEqual({ kind: "unpaired", refused: true });
  expect(await knock(target, vi.fn(), "password")).toEqual({
    kind: "unpaired",
    wrongPassword: true,
  });
  const request = vi.mocked(kit.pairDevice).mock.calls[1]![0];
  expect(JSON.parse(new TextDecoder().decode(request.data)).password).toBe("password");
});

it("does not report a busy or cancelled pairing as refusal", async () => {
  vi.mocked(kit.pairDevice).mockImplementation(async (_target, options) => {
    options.onCode?.("123456");
    throw new KeywireError("busy");
  });
  expect(await setUp(vi.fn())).toEqual({ kind: "unpaired", error: "keywire: busy" });
  vi.mocked(kit.pairDevice).mockRejectedValue(new DOMException("Cancelled", "AbortError"));
  expect(await setUp(vi.fn())).toEqual({ kind: "unpaired", error: "Cancelled" });
});

it("keeps the saved Network and drafts while pairing again is refused", async () => {
  vi.stubGlobal("location", { hash: "" });
  const { device } = await paired();
  vi.spyOn(device, "standing").mockReturnValue("ok");
  vi.spyOn(devices, "loadDevice").mockResolvedValue(device);
  const forget = vi.spyOn(device, "forget");
  const save = vi.spyOn(devices.deviceStore, "save");
  vi.mocked(kit.pairDevice).mockRejectedValue(new KeywireError("refused"));
  const elsewhere = { ...target, key: new Uint8Array(32).fill(8) };
  expect((await knock(elsewhere, vi.fn())).kind).toBe("unpaired");
  // Reloading goes back to it.
  expect(await setUp(vi.fn())).toEqual({ kind: "ready", device });
  expect(forget).not.toHaveBeenCalled();
  expect(save).not.toHaveBeenCalled();
  expect(devices.clearDeviceCaches).not.toHaveBeenCalled();
});

it("uses the stored device's standing and forgets revoked keys", async () => {
  vi.stubGlobal("location", { hash: "" });
  const f = await paired();
  vi.spyOn(devices, "loadDevice").mockResolvedValue(f.device);
  expect(await setUp(vi.fn())).toEqual({ kind: "expired" });
  vi.spyOn(f.device, "standing").mockReturnValue("revoked");
  const forget = vi.spyOn(f.device, "forget").mockResolvedValue();
  expect(await setUp(vi.fn())).toEqual({ kind: "revoked" });
  expect(forget).toHaveBeenCalledOnce();
  expect(kit.pairDevice).not.toHaveBeenCalled();
});

it("opens an admitted stored device on its invite without making another key", async () => {
  const f = await paired();
  vi.spyOn(f.device, "standing").mockReturnValue("ok");
  vi.spyOn(devices, "loadDevice").mockResolvedValue(f.device);
  expect(await setUp(vi.fn())).toEqual({ kind: "ready", device: f.device });
  expect(kit.pairDevice).not.toHaveBeenCalled();
});

it("keeps a device its storage fails to read for a moment, and never offers to pair over it", async () => {
  vi.stubGlobal("location", { hash: "" });
  const f = await paired();
  vi.spyOn(f.device, "standing").mockReturnValue("ok");
  const lost = new Error("Connection to Indexed Database server lost");
  const load = vi
    .spyOn(devices, "loadDevice")
    .mockRejectedValueOnce(lost)
    .mockResolvedValue(f.device);
  expect(await loadKept(async () => {})).toEqual({ device: f.device });
  load.mockReset().mockRejectedValue(lost);
  vi.useFakeTimers();
  try {
    const phase = setUp(vi.fn());
    await vi.runAllTimersAsync();
    expect(await phase).toEqual({ kind: "load-failed", error: lost.message });
  } finally {
    vi.useRealTimers();
  }
  expect(kit.pairDevice).not.toHaveBeenCalled();
});
