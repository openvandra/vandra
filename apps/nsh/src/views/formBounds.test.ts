import { expect, test } from "nsh/test";
import { httpsInputsValid } from "./HttpsPage.tsx";
import { worktreeBranchValid } from "./WorktreePicker.tsx";

test("HTTPS fields and worktree branch inputs reject oversized values", () => {
  expect(
    httpsInputsValid({ port: "443", certFile: "/example/cert", keyFile: "/example/key" }),
  ).toBe(true);
  expect(
    httpsInputsValid({ port: "443", certFile: `/${"x".repeat(4096)}`, keyFile: "/example/key" }),
  ).toBe(false);
  expect(worktreeBranchValid("sample")).toBe(true);
  expect(worktreeBranchValid("bad branch")).toBe(false);
  expect(worktreeBranchValid("x".repeat(4097))).toBe(false);
});
