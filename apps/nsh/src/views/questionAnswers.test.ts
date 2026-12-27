import { create } from "@bufbuild/protobuf";
import { QuestionSchema } from "@vandra/app";
import { expect, test } from "nsh/test";
import { questionAnswers } from "./questionAnswers.ts";

test("question answers retain choices or prefer a typed alternative", () => {
  const question = create(QuestionSchema, {
    id: "q",
    multiple: true,
    choices: [{ label: "One" }, { label: "Two" }],
  });
  expect(questionAnswers([question], { q: ["One", "Two"] })).toEqual([
    { questionId: "q", choices: ["One", "Two"], text: "" },
  ]);
  expect(questionAnswers([question], { q: ["One", "Another"] })).toEqual([
    { questionId: "q", choices: [], text: "Another" },
  ]);
});
