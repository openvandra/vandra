import { create } from "@bufbuild/protobuf";
import { Failure } from "@openvandra/keywire/state";
import { type Directories, DirectoriesSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { FolderBrowser } from "./folder-browser.ts";

const words = { notFound: "gone", invalid: "bad", failed: "Failed: {error}", limit: "full" };
const tree: Record<string, string[]> = {
  "/work/sam": ["app", "notes"],
  "/work/sam/app": ["src"],
  "/work/sam/app/src": [],
};
function node() {
  const asked: [string, boolean][] = [];
  const list = async (typed: string, hidden: boolean): Promise<Directories> => {
    asked.push([typed, hidden]);
    const path = typed || "/work/sam";
    const dirs = tree[path];
    if (!dirs) throw new Failure("not_found", "no such directory");
    return create(DirectoriesSchema, {
      path,
      home: "/work/sam",
      dirs: [...dirs, ...(hidden ? [".hidden"] : [])].map((name) => ({ name })),
    });
  };
  return { asked, list };
}
const never = new AbortController().signal;
const names = (browser: FolderBrowser) => browser.state.folder.children?.map((f) => f.name);

test("opens the home directory, then a folder in it, and picks it", async () => {
  const { list } = node();
  const browser = new FolderBrowser(list, () => {}, words);
  await browser.open("");
  expect(browser.state.selected).toBe("/work/sam");
  expect(names(browser)).toEqual(["app", "notes"]);
  const app = browser.state.folder.children![0]!;
  await browser.load(app, never);
  browser.select(app);
  expect(browser.state.selected).toBe("/work/sam/app");
  expect(browser.state.folder.children![0]!.children?.map((f) => f.id)).toEqual([
    "/work/sam/app/src",
  ]);
});

test("a typed path goes there, with ~ for home, and half of one changes nothing", async () => {
  const { list } = node();
  const browser = new FolderBrowser(list, () => {}, words);
  await browser.open("");
  await browser.navigate("/work/sam/ap");
  expect(browser.state.folder.id).toBe("/work/sam");
  expect(browser.state.error).toBe("");
  await browser.navigate("  ~/app  ");
  expect(browser.state.folder.id).toBe("/work/sam/app");
});

test("a folder that is gone opens the one it was in", async () => {
  const { list } = node();
  const browser = new FolderBrowser(list, () => {}, words);
  await browser.open("/work/sam/old");
  expect(browser.state.folder.id).toBe("/work/sam");
  expect(browser.state.loading).toBe(false);
});

test("hidden folders are asked for where it stands", async () => {
  const { asked, list } = node();
  const browser = new FolderBrowser(list, () => {}, words);
  await browser.open("/work/sam/app");
  await browser.showHidden(true);
  expect(asked.at(-1)).toEqual(["/work/sam/app", true]);
  expect(names(browser)).toEqual(["src", ".hidden"]);
});

test("a Node that fails is said, and one closed says nothing more", async () => {
  const said: string[] = [];
  const failing = new FolderBrowser(
    async () => {
      throw new Error("offline");
    },
    (state) => said.push(state.error),
    words,
  );
  await failing.open("");
  expect(failing.state.error).toBe("Failed: offline");
  const seen = said.length;
  const opening = failing.open("");
  failing.close();
  await opening;
  // Only that it began again, not its answer.
  expect(said.length).toBe(seen + 1);
});
