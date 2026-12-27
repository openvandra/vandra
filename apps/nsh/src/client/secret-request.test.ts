import { create } from "@bufbuild/protobuf";
import { AnswerSchema, RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { maxSecretLine, secretChoice, secretPage, secretProblem } from "./secret-request.ts";

test("a value the Node would refuse is not sent", () => {
  expect(secretProblem({ multiline: false }, "")).toBe("empty");
  expect(secretProblem({ multiline: false }, "a\nb")).toBe("lines");
  expect(secretProblem({ multiline: false }, "é".repeat(maxSecretLine / 2 + 1))).toBe("long");
  expect(secretProblem({ multiline: true }, "-----BEGIN-----\nkey\n")).toBe(undefined);
});

test("a card opens only plain web pages", () => {
  expect(secretPage("https://ci.example.com/tokens")?.host).toBe("ci.example.com");
  for (const bad of ["javascript:alert(1)", "file:///etc/passwd", "https://u:p@x.example", "x"])
    expect(secretPage(bad)).toBe(undefined);
});

test("only what the open request asks for is sent, and only to it", () => {
  const request = create(RequestSchema, {
    id: "secret",
    kind: { case: "secret", value: { fields: [{ name: "user" }, { name: "pass" }] } },
  });
  const other = create(RequestSchema, { id: "other", kind: { case: "permission", value: {} } });
  const values = { user: "ada", pass: "synthetic", stray: "kept here" };
  expect(secretChoice([request], "secret", values)).toEqual({ user: "ada", pass: "synthetic" });
  expect(() => secretChoice([request], "gone", values)).toThrow();
  expect(() => secretChoice([other], "other", values)).toThrow();
  let said = "";
  try {
    secretChoice([request], "secret", { pass: "synthetic" });
  } catch (cause) {
    said = String(cause);
  }
  expect(said).toBe("Error: Fill in every field.");
  request.answer = create(AnswerSchema, { optionId: "saved" });
  expect(() => secretChoice([request], "secret", values)).toThrow();
});
