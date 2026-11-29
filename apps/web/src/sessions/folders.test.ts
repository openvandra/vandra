import { expect, it } from "vitest";
import { childPath, crumbs, folderPath, looksAbsolute, parentOf } from "./folders.ts";

it.each([
  ["/", [{ name: "/", path: "/" }]],
  [
    "/home/example/project",
    [
      { name: "/", path: "/" },
      { name: "home", path: "/home" },
      { name: "example", path: "/home/example" },
      { name: "project", path: "/home/example/project" },
    ],
  ],
  ["C:\\", [{ name: "C:\\", path: "C:\\" }]],
  [
    "C:\\Users\\example\\project",
    [
      { name: "C:\\", path: "C:\\" },
      { name: "Users", path: "C:\\Users" },
      { name: "example", path: "C:\\Users\\example" },
      { name: "project", path: "C:\\Users\\example\\project" },
    ],
  ],
  [
    "D:/Projects",
    [
      { name: "D:/", path: "D:/" },
      { name: "Projects", path: "D:/Projects" },
    ],
  ],
  ["", []],
])("builds breadcrumbs for %s", (path, expected) => {
  expect(crumbs(path as string)).toEqual(expected);
});

it.each([
  ["/", "a", "/a"],
  ["/work", "project", "/work/project"],
  ["/work/", "project", "/work/project"],
  ["C:\\", "a", "C:\\a"],
  ["C:\\Users\\example", "project", "C:\\Users\\example\\project"],
  ["C:\\Projects\\", "nested", "C:\\Projects\\nested"],
  ["D:/", "a", "D:/a"],
  ["D:/Projects", "a", "D:/Projects/a"],
  ["/work", "folder with spaces", "/work/folder with spaces"],
])("joins %s and %s", (dir, name, expected) => {
  expect(childPath(dir, name)).toBe(expected);
});

it.each([
  ["", ""],
  ["/", ""],
  ["/work", "/"],
  ["/work/project", "/work"],
  ["C:\\", ""],
  ["C:\\Users", "C:\\"],
  ["C:\\Users\\example", "C:\\Users"],
  ["D:/", ""],
  ["D:/Projects/example", "D:/Projects"],
])("finds the parent of %s", (path, expected) => {
  expect(parentOf(path)).toBe(expected);
});

it.each(["/", "/work/project", "C:\\", "C:\\Projects", "D:/", "d:/Projects", "/work/../other"])(
  "leaves absolute path validation to the Node: %s",
  (path) => expect(looksAbsolute(path)).toBe(true),
);

it.each([
  "",
  "project",
  "./project",
  "../project",
  "~/project",
  "C:",
  "C:project",
  "\\project",
  "1:\\project",
])("rejects obviously relative paths: %s", (path) => expect(looksAbsolute(path)).toBe(false));

it.each(["", "recent", "home", "~/work", "relative/path"])(
  "gives an unresolved place no editable path: %s",
  (id) => {
    expect(folderPath(id)).toBe("");
  },
);
it.each(["/", "/work/orchard", "C:\\Projects", "D:/Projects"])(
  "keeps a real directory path: %s",
  (id) => {
    expect(folderPath(id)).toBe(id);
  },
);
