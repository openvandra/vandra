import { expect, it } from "vitest";
import { passwordProblem } from "./password.ts";

it("takes passwords of 8 to 128 UTF-8 bytes, as the Node does", () => {
  expect(passwordProblem("seven77")).toBe("password.short");
  expect(passwordProblem("eight888")).toBeUndefined();
  expect(
    passwordProblem(
      "密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码密码",
    ),
  ).toBe("password.long");
  expect(passwordProblem("密码密码")).toBeUndefined();
});
