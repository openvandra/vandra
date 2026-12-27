import { create } from "@bufbuild/protobuf";
import { RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { currentRequest, requestSummary } from "./requestWaiting.ts";

test("waiting transcript selects an unanswered permission before questions", () => {
  const questions = create(RequestSchema, {
    id: "q",
    kind: { case: "questions", value: { questions: [{ id: "one" }, { id: "two" }] } },
  });
  const permission = create(RequestSchema, {
    id: "p",
    kind: { case: "permission", value: { tool: "Shell", title: "List files" } },
  });
  expect(currentRequest([questions, permission])?.id).toBe("p");
  expect(requestSummary(permission)).toBe("Allow Shell? List files");
  expect(requestSummary(questions)).toBe("The agent has 2 questions");
  expect(currentRequest([])).toBeUndefined();
});
