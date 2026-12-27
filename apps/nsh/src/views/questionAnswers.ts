import type { Question } from "@vandra/app";

export type QuestionResponse = { questionId: string; choices: string[]; text: string };

export function questionAnswers(
  questions: readonly Question[],
  answers: Record<string, string[]>,
): QuestionResponse[] {
  return questions.map((question) => {
    const values = (answers[question.id] ?? []).filter((value) => value !== "");
    const labels = new Set(question.choices.map((choice) => choice.label));
    const text = values.find((value) => !labels.has(value)) ?? "";
    return {
      questionId: question.id,
      choices: text ? [] : values.filter((value) => labels.has(value)),
      text,
    };
  });
}
