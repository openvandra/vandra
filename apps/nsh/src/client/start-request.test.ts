import { create } from "@bufbuild/protobuf";
import { AnswerSchema, RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { startAnswer } from "./start-request.ts";

test("session-start answers require the current request and preserve the Node's original prompt", () => {
  const request = create(RequestSchema, {
    id: "start",
    kind: {
      case: "start",
      value: {
        prompt: "Synthetic original",
        choice: { agent: "fake", node: "synthetic", title: "Child" },
      },
    },
  });
  if (request.kind.case !== "start" || !request.kind.value.choice)
    throw new Error("Missing choice");
  const choice = request.kind.value.choice;
  expect(
    startAnswer([request], request.id, { ...choice, prompt: "Synthetic original" })?.prompt,
  ).toBe("");
  expect(
    startAnswer([request], request.id, { ...choice, prompt: "Edited synthetic prompt" })?.prompt,
  ).toBe("Edited synthetic prompt");
  expect(startAnswer([request], request.id, null)).toBe(null);
  expect(() => startAnswer([], request.id, choice)).toThrow();
  expect(() =>
    startAnswer([request], request.id, { ...choice, prompt: "x".repeat(65537) }),
  ).toThrow();
  request.answer = create(AnswerSchema, { optionId: "cancel" });
  expect(() => startAnswer([request], request.id, choice)).toThrow();
});
