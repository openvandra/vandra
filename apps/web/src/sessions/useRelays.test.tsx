import { create } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import * as app from "@vandra/app";
import { RelaysSchema } from "@vandra/app";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, expect, it, vi } from "vitest";
import { useRelays } from "./useRelays.ts";

vi.mock("react", async (original) => ({ ...(await original<typeof import("react")>()) }));
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});
const client = {} as Remote;
const saved = create(RelaysSchema, { urls: ["wss://relay.example/"] });
function mount() {
  const document = Object.assign(new EventTarget(), { visibilityState: "visible" });
  vi.stubGlobal("document", document);
  const setState = vi.fn();
  const setError = vi.fn();
  const setBusy = vi.fn();
  vi.spyOn(React, "useState")
    .mockReturnValueOnce([undefined, setState])
    .mockReturnValueOnce(["", setError])
    .mockReturnValueOnce([false, setBusy]);
  const effect = vi.spyOn(React, "useEffect");
  let api!: ReturnType<typeof useRelays>;
  renderToStaticMarkup(
    <Probe
      onRender={(value) => {
        api = value;
      }}
    />,
  );
  const cleanup = effect.mock.calls[0]![0]();
  return {
    api,
    document,
    setState,
    setError,
    setBusy,
    cleanup: () => {
      if (typeof cleanup === "function") cleanup();
    },
  };
}

it("reads immediately, polls every five visible seconds, refreshes on return and stops on cleanup", async () => {
  vi.useFakeTimers();
  const get = vi.spyOn(app, "getRelays").mockResolvedValue(saved);
  const { document, cleanup, setState } = mount();
  expect(get).toHaveBeenCalledExactlyOnceWith(client);
  await vi.advanceTimersByTimeAsync(4999);
  expect(get).toHaveBeenCalledTimes(1);
  await vi.advanceTimersByTimeAsync(1);
  expect(get).toHaveBeenCalledTimes(2);
  expect(setState).toHaveBeenLastCalledWith(saved);
  document.visibilityState = "hidden";
  await vi.advanceTimersByTimeAsync(15000);
  expect(get).toHaveBeenCalledTimes(2);
  document.visibilityState = "visible";
  document.dispatchEvent(new Event("visibilitychange"));
  await Promise.resolve();
  expect(get).toHaveBeenCalledTimes(3);
  cleanup();
  document.dispatchEvent(new Event("visibilitychange"));
  await vi.advanceTimersByTimeAsync(10000);
  expect(get).toHaveBeenCalledTimes(3);
});

it("refreshes immediately after saving and keeps the Node's returned state", async () => {
  const get = vi.spyOn(app, "getRelays").mockResolvedValue(saved);
  const set = vi.spyOn(app, "setRelays").mockResolvedValue(saved);
  const { api, setState, setBusy, cleanup } = mount();
  await Promise.resolve();
  expect(await api.save(saved.urls)).toBe(true);
  expect(set).toHaveBeenCalledExactlyOnceWith(client, saved.urls);
  expect(get).toHaveBeenCalledTimes(2);
  expect(setState).toHaveBeenLastCalledWith(saved);
  expect(setBusy.mock.calls).toEqual([[true], [false]]);
  cleanup();
});

it("reports query and save failures without replacing the last state", async () => {
  vi.spyOn(app, "getRelays").mockRejectedValue(new Error("Connection lost"));
  vi.spyOn(app, "setRelays").mockRejectedValue(new Error("Unavailable"));
  const { api, setError, setState, setBusy, cleanup } = mount();
  await Promise.resolve();
  expect(setError).toHaveBeenLastCalledWith("Not done: Connection lost");
  expect(await api.save([])).toBe(false);
  expect(setError).toHaveBeenLastCalledWith("Not done: Unavailable");
  expect(setState).not.toHaveBeenCalled();
  expect(setBusy).toHaveBeenLastCalledWith(false);
  cleanup();
});

it("bounds pending reads and rejects stale results overtaken by a save or cleanup", async () => {
  vi.useFakeTimers();
  let resolve!: (value: app.Relays) => void;
  const get = vi
    .spyOn(app, "getRelays")
    .mockImplementationOnce(
      () =>
        new Promise((yes) => {
          resolve = yes;
        }),
    )
    .mockResolvedValue(saved);
  vi.spyOn(app, "setRelays").mockResolvedValue(saved);
  const { api, setState, cleanup } = mount();
  await vi.advanceTimersByTimeAsync(15000);
  expect(get).toHaveBeenCalledTimes(1);
  await api.save(saved.urls);
  setState.mockClear();
  resolve(create(RelaysSchema));
  await vi.advanceTimersByTimeAsync(0);
  expect(get).toHaveBeenCalledTimes(2);
  expect(setState).toHaveBeenCalledExactlyOnceWith(saved);
  cleanup();
  setState.mockClear();
  expect(await api.save([])).toBe(false);
  expect(setState).not.toHaveBeenCalled();
});

it("ignores reads completed after leaving the page", async () => {
  let resolve!: (value: app.Relays) => void;
  vi.spyOn(app, "getRelays").mockImplementation(
    () =>
      new Promise((yes) => {
        resolve = yes;
      }),
  );
  const { cleanup, setState } = mount();
  cleanup();
  resolve(saved);
  await Promise.resolve();
  expect(setState).not.toHaveBeenCalled();
});

function Probe({ onRender }: { onRender: (value: ReturnType<typeof useRelays>) => void }) {
  onRender(useRelays(client));
  return null;
}
