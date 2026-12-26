import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { DirectoriesSchema, ListDirectoriesSchema } from "@vandra/app";
import { expect, it, vi } from "vitest";
import { t } from "../shared/messages.ts";
import { folderNavigation } from "./folderNavigation.ts";
import { childPath } from "./folders.ts";

function directories(path: string, parent = "") {
  return toBinary(
    DirectoriesSchema,
    create(DirectoriesSchema, { path, parent, home: "/home/example" }),
  );
}

function browser() {
  const query = vi.fn().mockResolvedValue(directories("/home/example", "/home"));
  const navigation = folderNavigation({ query } as unknown as Remote);
  const calls = () =>
    query.mock.calls.map(([name, data]) => ({
      name,
      ...fromBinary(ListDirectoriesSchema, data),
    }));
  return { navigation, query, calls };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

it("opens the Node's home, enters a child and goes up using the listed parent", async () => {
  const { navigation, query, calls } = browser();
  await navigation.open("");
  expect(calls()[0]).toMatchObject({ name: "file.list", path: "", hidden: false });
  expect(navigation.getSnapshot().path).toBe("/home/example");
  query.mockResolvedValueOnce(directories("/home/example/project", "/home/example"));
  await navigation.navigate(childPath(navigation.getSnapshot().listing!.path, "project"));
  expect(calls()[1]!.path).toBe("/home/example/project");
  await navigation.navigate(navigation.getSnapshot().listing!.parent);
  expect(calls()[2]!.path).toBe("/home/example");
});

it("starts at a Windows directory and submits a typed absolute path unchanged", async () => {
  const { navigation, calls } = browser();
  await navigation.open("C:\\Projects");
  navigation.editPath("D:/Projects/../Example");
  await navigation.enterPath();
  expect(calls().map((call) => call.path)).toEqual(["C:\\Projects", "D:/Projects/../Example"]);
});

it("rejects a relative path without querying and keeps the last good listing", async () => {
  const { navigation, query } = browser();
  await navigation.open("");
  const listing = navigation.getSnapshot().listing;
  for (const path of ["", "relative", "C:relative"]) {
    navigation.editPath(path);
    await navigation.enterPath();
    expect(navigation.getSnapshot()).toMatchObject({ listing, error: t("folders.absolute") });
  }
  expect(query).toHaveBeenCalledOnce();
});

it.each([
  [new Failure("not_found", "missing"), t("folders.notFound")],
  [new Failure("invalid", "unclean"), t("folders.invalid")],
  [
    new Failure("denied", "blocked"),
    t("folders.failed", { error: "keywire: state denied: blocked" }),
  ],
  [new Error("offline"), t("folders.failed", { error: "offline" })],
])("shows a failure inline and retains navigable directories: %s", async (error, message) => {
  const { navigation, query } = browser();
  await navigation.open("");
  const listing = navigation.getSnapshot().listing;
  query.mockRejectedValueOnce(error);
  await navigation.navigate("/missing");
  expect(navigation.getSnapshot()).toMatchObject({ listing, loading: false, error: message });
  await navigation.navigate("");
  expect(navigation.getSnapshot().error).toBe("");
});

it.each([false, true])("ignores stale navigation responses (failure: %s)", async (failure) => {
  const { navigation, query } = browser();
  const old = deferred<Uint8Array>();
  query.mockReturnValueOnce(old.promise);
  const first = navigation.open("/old");
  query.mockResolvedValueOnce(directories("/latest"));
  await navigation.navigate("/latest");
  if (failure) old.reject(new Failure("not_found", "old"));
  else old.resolve(directories("/old"));
  await first;
  expect(navigation.getSnapshot()).toMatchObject({ path: "/latest", loading: false, error: "" });
});

it("invalidates pending requests on close, even if the same start reopens", async () => {
  const { navigation, query } = browser();
  const old = deferred<Uint8Array>();
  query.mockReturnValueOnce(old.promise);
  const first = navigation.open("/start");
  navigation.close();
  await navigation.open("/start");
  old.resolve(directories("/old"));
  await first;
  expect(navigation.getSnapshot().path).toBe("/home/example");
});

it("re-lists the listed folder when hidden changes and keeps the toggle during navigation", async () => {
  const { navigation, query, calls } = browser();
  await navigation.open("");
  query.mockRejectedValueOnce(new Failure("not_found", "missing"));
  await navigation.navigate("/missing");
  await navigation.showHidden(true);
  expect(calls().at(-1)).toMatchObject({ path: "/home/example", hidden: true });
  await navigation.navigate("/other");
  expect(calls().at(-1)).toMatchObject({ path: "/other", hidden: true });
  await navigation.showHidden(false);
  expect(navigation.getSnapshot().hidden).toBe(false);
});

it("lets the latest hidden toggle win", async () => {
  const { navigation, query } = browser();
  await navigation.open("");
  const old = deferred<Uint8Array>();
  query.mockReturnValueOnce(old.promise);
  const first = navigation.showHidden(true);
  await navigation.showHidden(false);
  old.resolve(directories("/stale"));
  await first;
  expect(navigation.getSnapshot()).toMatchObject({ path: "/home/example", hidden: false });
});

it("chooses the listed path, closes only after acceptance, and prevents repeated submissions", async () => {
  const { navigation } = browser();
  await navigation.open("");
  navigation.editPath("/unsubmitted");
  const outcome = deferred<{ accepted: boolean }>();
  const choose = vi.fn().mockReturnValue(outcome.promise);
  const close = vi.fn();
  const pending = navigation.choose(choose, close);
  await navigation.choose(choose, close);
  expect(choose).toHaveBeenCalledExactlyOnceWith("/home/example");
  expect(close).not.toHaveBeenCalled();
  outcome.resolve({ accepted: true });
  await pending;
  expect(close).toHaveBeenCalledOnce();
});

it("keeps rejected choices open with the supplied message, and accepts a void callback", async () => {
  const { navigation } = browser();
  await navigation.open("");
  const close = vi.fn();
  await navigation.choose(async () => ({ accepted: false, message: "Synthetic rejection" }), close);
  expect(navigation.getSnapshot()).toMatchObject({ choosing: false, error: "Synthetic rejection" });
  expect(close).not.toHaveBeenCalled();
  await navigation.choose(() => ({ accepted: false }), close);
  expect(navigation.getSnapshot().error).toBe(t("folders.rejected"));
  await navigation.choose(() => {}, close);
  expect(close).toHaveBeenCalledOnce();
});

it("shows thrown choice errors and ignores a choice result after closing and reopening", async () => {
  const { navigation } = browser();
  await navigation.open("");
  const close = vi.fn();
  await navigation.choose(() => {
    throw new Error("offline");
  }, close);
  expect(navigation.getSnapshot()).toMatchObject({
    choosing: false,
    error: t("folders.failed", { error: "offline" }),
  });
  const outcome = deferred<{ accepted: boolean }>();
  const pending = navigation.choose(() => outcome.promise, close);
  navigation.close();
  await navigation.open("");
  outcome.resolve({ accepted: true });
  await pending;
  expect(close).not.toHaveBeenCalled();
});

it("disables choosing before a listing and during navigation", async () => {
  const { navigation, query } = browser();
  const choose = vi.fn();
  const close = vi.fn();
  await navigation.choose(choose, close);
  const pending = deferred<Uint8Array>();
  query.mockReturnValueOnce(pending.promise);
  const loading = navigation.open("");
  await navigation.choose(choose, close);
  expect(choose).not.toHaveBeenCalled();
  pending.resolve(directories("/home/example"));
  await loading;
});

it("notifies subscribers and removes them when the browser unmounts", () => {
  const { navigation } = browser();
  const listener = vi.fn();
  const unsubscribe = navigation.subscribe(listener);
  navigation.editPath("/first");
  expect(listener).toHaveBeenCalledOnce();
  unsubscribe();
  navigation.editPath("/second");
  expect(listener).toHaveBeenCalledOnce();
});
