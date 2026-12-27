import { create } from "@bufbuild/protobuf";
import { AnswerSchema, RequestSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { permissionChoice, questionsChoice } from "./requests.ts";

test("only a currently offered option on an unanswered permission can be submitted", () => {
  const request = create(RequestSchema, {
    id: "permission",
    kind: { case: "permission", value: { options: [{ id: "allow" }, { id: "deny" }] } },
  });
  expect(permissionChoice([request], request.id, "deny")).toBe(request);
  expect(() => permissionChoice([request], request.id, "invented")).toThrow();
  expect(() => permissionChoice([], request.id, "allow")).toThrow();
  request.answer = create(AnswerSchema, { optionId: "deny" });
  expect(() => permissionChoice([request], request.id, "allow")).toThrow();
});

test("question answers require the current complete request and preserve decline", () => {
  const request = create(RequestSchema, {
    id: "questions",
    kind: {
      case: "questions",
      value: {
        questions: [
          { id: "db", choices: [{ label: "SQLite" }], other: true },
          { id: "extras", choices: [{ label: "Docs" }, { label: "Tests" }], multiple: true },
        ],
      },
    },
  });
  const answers = [
    { questionId: "db", choices: [], text: "Synthetic DB" },
    { questionId: "extras", choices: ["Docs", "Tests"], text: "" },
  ];
  questionsChoice([request], request.id, answers);
  questionsChoice([request], request.id, []);
  expect(() => questionsChoice([request], request.id, answers.slice(0, 1))).toThrow();
  expect(() =>
    questionsChoice([request], request.id, [answers[0], { ...answers[1], choices: ["invented"] }]),
  ).toThrow();
  request.answer = create(AnswerSchema, {});
  expect(() => questionsChoice([request], request.id, answers)).toThrow();
});
