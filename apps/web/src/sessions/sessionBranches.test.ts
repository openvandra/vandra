import { expect, it } from "vitest";
import { childFold } from "@/components/agent-app/child-fold.ts";
import { fewerChildren, nestUnder } from "./projects.ts";

it("folds a running branch by default without losing its counts across an archive", () => {
  const parent = new Map([
    ["hidden", "root"],
    ["branch", "hidden"],
    ["leaf", "branch"],
  ]);
  const [rows] = nestUnder(
    [
      [
        { id: "root", title: "Root" },
        { id: "branch", title: "Branch" },
        { id: "leaf", title: "Leaf", status: "running", running: true },
      ],
    ],
    (id) => parent.get(id),
  );
  const [root] = fewerChildren(rows!);
  expect(root?.summary).toMatchObject({ total: 2, running: 1, current: false });
  expect(childFold(root!.children!, root!.summary!.current)).toEqual([]);
  expect(childFold(root!.children!, true).map((child) => child.id)).toEqual(["branch"]);
});

it("keeps a conversation reachable when its ancestors form a cycle", () => {
  const parents = new Map([
    ["child", "a"],
    ["a", "b"],
    ["b", "a"],
  ]);
  const [rows] = nestUnder([["child", "a", "b"].map((id) => ({ id, title: id }))], (id) =>
    parents.get(id),
  );
  expect(rows?.map((row) => row.id)).toEqual(["a"]);
  expect(rows?.[0]?.children?.map((row) => row.id)).toEqual(["child", "b"]);
});
