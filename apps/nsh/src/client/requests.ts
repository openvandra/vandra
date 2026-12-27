import type { AppCommands, Request } from "@vandra/app";

export function permissionChoice(requests: readonly Request[], id: string, option: string) {
  const request = requests.find((r) => r.id === id);
  if (
    !request ||
    request.answer ||
    request.kind.case !== "permission" ||
    !request.kind.value.options.some((o) => o.id === option)
  )
    throw new Error("This permission request has changed. Review it again.");
  return request;
}

export type QuestionResponses = Parameters<AppCommands["answerQuestions"]>[1];
export function questionsChoice(
  requests: readonly Request[],
  id: string,
  answers: QuestionResponses,
) {
  const request = requests.find((r) => r.id === id);
  if (!request || request.answer || request.kind.case !== "questions")
    throw new Error("These questions have changed. Review them again.");
  if (!answers.length) return;
  const questions = request.kind.value.questions;
  if (
    answers.length !== questions.length ||
    new Set(answers.map((a) => a.questionId)).size !== answers.length
  )
    throw new Error("Answer every question, or decline them all.");
  for (const answer of answers) {
    const question = questions.find((q) => q.id === answer.questionId);
    if (
      !question ||
      (answer.text && answer.choices.length) ||
      (!answer.text.trim() && !answer.choices.length) ||
      (answer.text && question.choices.length > 0 && !question.other) ||
      new TextEncoder().encode(answer.text).length > 64 * 1024 ||
      (!question.multiple && answer.choices.length > 1) ||
      new Set(answer.choices).size !== answer.choices.length ||
      answer.choices.some((choice) => !question.choices.some((c) => c.label === choice))
    )
      throw new Error("Review the answer to each question.");
  }
}
