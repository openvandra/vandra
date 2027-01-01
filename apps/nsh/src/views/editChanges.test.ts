import { create } from "@bufbuild/protobuf";
import { FileChangeKind, FileChangeSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { editChanges, editToolParts } from "./editChanges.ts";

test("multi-file edits retain paths, unique identities and truncation", () => {
  const steps = editChanges("edit", [
    create(FileChangeSchema, { path: "src/new.ts", kind: FileChangeKind.ADD, diff: "hello\n" }),
    create(FileChangeSchema, {
      path: "src/old.ts",
      movePath: "src/next.ts",
      kind: FileChangeKind.UPDATE,
      diff: "@@ -1 +1 @@\n-old\n+new",
      diffTruncated: true,
    }),
    create(FileChangeSchema, { path: "src/gone.ts", kind: FileChangeKind.DELETE, diff: "gone\n" }),
  ]);
  expect(steps.map((step) => step.id)).toEqual(["edit", "edit:1", "edit:2"]);
  expect(steps[0].kind).toBe("write");
  expect(steps[0].diff?.includes("+++ b/src/new.ts")).toBe(true);
  expect(steps[1].path).toBe("src/next.ts");
  expect(steps[1].truncated).toBe(true);
  expect(steps[2].diff?.includes("+++ /dev/null")).toBe(true);
});

test("edit steps show their diffs instead of the generic tool result", () => {
  const changes = editChanges("edit", [
    create(FileChangeSchema, {
      path: "src/example.ts",
      kind: FileChangeKind.UPDATE,
      diff: "@@ -1 +1 @@\n-old\n+new",
    }),
    create(FileChangeSchema, { path: "src/next.ts", kind: FileChangeKind.ADD, diff: "new" }),
  ]);
  const base = {
    type: "tool" as const,
    id: "edit",
    status: "done" as const,
    kind: "edit",
    output: "ran: example.ts",
    outputTruncated: "end" as const,
    slots: ["details"],
  };
  const parts = editToolParts(base, changes);
  expect(parts.map((part) => part.id)).toEqual(["edit", "edit:1"]);
  expect(parts.map((part) => part.path)).toEqual(["src/example.ts", "src/next.ts"]);
  expect(
    parts.every((part) => !!part.diff && part.output === undefined && part.slots === undefined),
  ).toBe(true);
  expect(editToolParts(base, [])[0].output).toBeUndefined();
});

for (const [kind, sign] of [
  [FileChangeKind.ADD, "+"],
  [FileChangeKind.DELETE, "-"],
] as const) {
  test(`long file contents retain the unified change sign ${sign}`, () => {
    const diff = "line with a marker 🌱\n".repeat(1600);
    const [part] = editChanges("file", [
      create(FileChangeSchema, { path: "source.txt", kind, diff }),
    ]);
    expect(
      part.diff?.startsWith(
        sign === "+" ? "--- /dev/null\n+++ b/source.txt" : "--- a/source.txt\n+++ /dev/null",
      ),
    ).toBe(true);
    expect(
      part.diff
        ?.split("\n")
        .slice(3, -1)
        .every((line) => line.startsWith(sign)),
    ).toBe(true);
  });
}
