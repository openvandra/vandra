import { create } from "@bufbuild/protobuf";
import { FileChangeKind, FileChangeSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { unifiedDiff } from "./diff.ts";

const change = (kind: FileChangeKind, diff: string, movePath = "") =>
  create(FileChangeSchema, { path: "src/x.ts", kind, diff, movePath });

describe("unifiedDiff", () => {
  it("keeps a diff that has its headers", () => {
    const diff = "--- a/src/x.ts\n+++ b/src/x.ts\n@@ -1 +1 @@\n-old\n+new\n";
    expect(unifiedDiff(change(FileChangeKind.UPDATE, diff))).toBe(diff);
  });

  it("gives hunks their file's headers, moved or not", () => {
    expect(unifiedDiff(change(FileChangeKind.UPDATE, "@@ -1 +1 @@\n-a\n+b\n", "src/y.ts"))).toBe(
      "--- a/src/x.ts\n+++ b/src/y.ts\n@@ -1 +1 @@\n-a\n+b\n",
    );
  });

  it("shows a new file's content as added and a deleted one's as removed", () => {
    expect(unifiedDiff(change(FileChangeKind.ADD, "a\nb\n"))).toBe(
      "--- /dev/null\n+++ b/src/x.ts\n@@ -0,0 +1,2 @@\n+a\n+b\n",
    );
    expect(unifiedDiff(change(FileChangeKind.DELETE, "a\n"))).toBe(
      "--- a/src/x.ts\n+++ /dev/null\n@@ -1,1 +0,0 @@\n-a\n",
    );
  });
});
