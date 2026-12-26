import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { Failure, type Remote } from "@openvandra/keywire/state";
import { DirectoriesSchema, ListDirectoriesSchema } from "@vandra/app";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { projectFolders } from "./projectFolders.ts";

function listing(
  path: string,
  dirs: { name: string; repository?: boolean }[] = [],
  partial = false,
) {
  return toBinary(
    DirectoriesSchema,
    create(DirectoriesSchema, { path, home: "/home/example", dirs, partial }),
  );
}
function setup(respond: (path: string, hidden: boolean) => Uint8Array | Promise<Uint8Array>) {
  const query = vi.fn((_name: string, payload: Uint8Array) => {
    const { path, hidden } = fromBinary(ListDirectoriesSchema, payload);
    return Promise.resolve(respond(path, hidden));
  });
  return { query, navigation: projectFolders({ query } as unknown as Remote) };
}
it("loads a folder tree, ignores partial nonexistent paths and passes hidden-directory choices", async () => {
  const { navigation, query } = setup((path, hidden) => {
    if (path === "/work/or") throw new Failure("not_found", "Synthetic partial path");
    return listing(
      path,
      hidden
        ? [{ name: ".cache" }, { name: "orchard", repository: true }]
        : [{ name: "orchard", repository: true }],
      true,
    );
  });
  await navigation.open("/work");
  const orchard = navigation.getSnapshot().folder.children![0]!;
  expect(orchard.description).toBeUndefined();
  expect(renderToStaticMarkup(orchard.icon)).toContain('aria-label="Git repository"');
  expect(navigation.getSnapshot()).toMatchObject({
    folder: { id: "/work", children: [{ id: "/work/orchard" }] },
    partial: true,
    loading: false,
  });
  await navigation.navigate("/work/or");
  expect(navigation.getSnapshot()).toMatchObject({ folder: { id: "/work" }, error: "" });
  await navigation.showHidden(true);
  expect(navigation.getSnapshot().folder.children!.map((f) => f.name)).toEqual([
    ".cache",
    "orchard",
  ]);
  expect(fromBinary(ListDirectoriesSchema, query.mock.calls.at(-1)![1])).toMatchObject({
    path: "/work",
    hidden: true,
  });
});
it("resolves home paths and starts a pasted partial path at its existing parent", async () => {
  const { navigation } = setup((path) => {
    if (path === "/home/example/pro") throw new Failure("not_found", "Synthetic partial");
    return listing(path || "/home/example");
  });
  await navigation.open("~/pro");
  expect(navigation.getSnapshot().folder.id).toBe("/home/example");
  await navigation.navigate("~/projects");
  expect(navigation.getSnapshot().folder.id).toBe("/home/example/projects");
});
it("keeps stale and aborted folder responses out of the current tree", async () => {
  let release!: (value: Uint8Array) => void;
  const { navigation } = setup((path) =>
    path === "/slow" || path === "/work/slow"
      ? new Promise((resolve) => {
          release = resolve;
        })
      : listing(path, [{ name: "slow" }]),
  );
  const old = navigation.open("/slow");
  await navigation.open("/work");
  release(listing("/slow"));
  await old;
  expect(navigation.getSnapshot().folder.id).toBe("/work");
  const controller = new AbortController();
  const load = navigation.load(navigation.getSnapshot().folder.children![0]!, {
    signal: controller.signal,
  });
  controller.abort();
  release(listing("/work/slow", [{ name: "late" }]));
  await load;
  expect(navigation.getSnapshot().folder.children![0]!.children).toBeUndefined();
  const pending = navigation.open("/slow");
  navigation.close();
  release(listing("/slow"));
  await pending;
  expect(navigation.getSnapshot().folder.id).toBe("/work");
});
it("bounds retained loaded levels without silently evicting open folders", async () => {
  const { navigation } = setup((path) =>
    listing(
      path,
      path === "/work"
        ? Array.from({ length: 40 }, (_, i) => ({ name: `folder-${i}` }))
        : [{ name: "child" }],
    ),
  );
  await navigation.open("/work");
  for (const folder of navigation.getSnapshot().folder.children!)
    await navigation.load(folder, { signal: new AbortController().signal });
  expect(
    navigation.getSnapshot().folder.children!.filter((f) => f.children !== undefined),
  ).toHaveLength(31);
  expect(navigation.getSnapshot().folder.id).toBe("/work");
  expect(navigation.getSnapshot().error).toContain("Too many folders");
  await navigation.navigate("/work/folder-39");
  expect(navigation.getSnapshot().error).toBe("");
});
it("shows the Node's folder rejection and closes only after an accepted add", async () => {
  const { navigation } = setup((path) => listing(path));
  await navigation.open("/work");
  const close = vi.fn();
  const add = vi.fn().mockResolvedValue({ accepted: false, message: "Synthetic rejected folder" });
  await navigation.choose(navigation.getSnapshot().folder, add, close);
  expect(close).not.toHaveBeenCalled();
  expect(navigation.getSnapshot()).toMatchObject({
    choosing: false,
    error: "Synthetic rejected folder",
  });
  add.mockResolvedValue({ accepted: true });
  await navigation.choose(navigation.getSnapshot().folder, add, close);
  expect(add).toHaveBeenCalledWith("/work");
  expect(close).toHaveBeenCalledOnce();
});

it("keeps the shown folder selected when refreshing hidden files", async () => {
  const { navigation, query } = setup((path, hidden) =>
    listing(path, [{ name: hidden ? ".cache" : "seedlings" }]),
  );
  await navigation.open("/work");
  navigation.select({ id: "/work/orchard", name: "orchard", directory: true });
  await navigation.showHidden(true);
  expect(navigation.getSnapshot()).toMatchObject({
    folder: { id: "/work/orchard", children: [{ name: ".cache" }] },
    selected: "/work/orchard",
    hidden: true,
  });
  expect(fromBinary(ListDirectoriesSchema, query.mock.calls.at(-1)![1])).toMatchObject({
    path: "/work/orchard",
    hidden: true,
  });
});
it("does not load a synthetic place id as if it were a directory", async () => {
  const { navigation, query } = setup((path) => listing(path));
  await navigation.load(
    { id: "recent", name: "Recent", directory: true },
    { signal: new AbortController().signal },
  );
  expect(query).not.toHaveBeenCalled();
});
