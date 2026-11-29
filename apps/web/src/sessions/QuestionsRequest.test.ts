import { create } from "@bufbuild/protobuf";
import { QuestionSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { answersOf } from "./QuestionsRequest.tsx";

describe("answersOf", () => {
  it("tells choices from a typed answer", () => {
    const questions = [
      create(QuestionSchema, {
        id: "db",
        other: true,
        choices: [{ label: "SQLite" }, { label: "Postgres" }],
      }),
      create(QuestionSchema, {
        id: "extras",
        multiple: true,
        choices: [{ label: "Docs" }, { label: "Tests" }],
      }),
      create(QuestionSchema, { id: "name" }),
    ];
    const data = new FormData();
    data.append("db", "MySQL");
    data.append("extras", "Docs");
    data.append("extras", "Tests");
    data.append("name", "");
    data.append("name", "vandra");
    expect(answersOf(questions, data)).toEqual([
      { questionId: "db", choices: [], text: "MySQL" },
      { questionId: "extras", choices: ["Docs", "Tests"], text: "" },
      { questionId: "name", choices: [], text: "vandra" },
    ]);
  });
});
