import { create } from "@bufbuild/protobuf";
import { AnswerSchema, RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { canAnswerQuestions } from "./questionRequest.ts";

test("questions cannot be submitted after an uncertain or recorded answer, or while offline", () => {
  const request = create(RequestSchema, { id: "request", kind: { case: "questions", value: {} } });
  const ready = {
    connected: true,
    available: true,
    pending: false,
    accepted: false,
    uncertain: false,
  };
  expect(canAnswerQuestions(request, ready)).toBe(true);
  expect(canAnswerQuestions(request, { ...ready, uncertain: true })).toBe(false);
  expect(canAnswerQuestions(request, { ...ready, connected: false })).toBe(false);
  request.answer = create(AnswerSchema);
  expect(canAnswerQuestions(request, ready)).toBe(false);
});
