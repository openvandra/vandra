import { Uncertain } from "@openvandra/keywire/state";
import type { Request } from "@vandra/app";
import { signal } from "nsh";
import { t } from "./views/messages.ts";
import { QuestionsView } from "./views/QuestionsView.tsx";
import type { QuestionResponse } from "./views/questionAnswers.ts";
import { canAnswerQuestions } from "./views/questionRequest.ts";

export function QuestionRequest(props: {
  request: Request;
  connected: boolean;
  onAnswer?: (id: string, answers: QuestionResponse[]) => Promise<void>;
}) {
  const pending = signal(false);
  const uncertain = signal(false);
  const accepted = signal(false);
  const error = signal("");
  const answer = async (answers: QuestionResponse[]) => {
    if (
      !canAnswerQuestions(props.request, {
        connected: props.connected,
        available: !!props.onAnswer,
        pending: pending(),
        accepted: accepted(),
        uncertain: uncertain(),
      }) ||
      !props.onAnswer
    )
      return;
    pending.set(true);
    error.set("");
    try {
      await props.onAnswer(props.request.id, answers);
      accepted.set(true);
    } catch (cause) {
      if (cause instanceof Uncertain) uncertain.set(true);
      if (!(cause instanceof Uncertain)) error.set(String(cause));
    } finally {
      pending.set(false);
    }
  };
  return (
    <QuestionsView
      request={props.request}
      connected={props.connected}
      unavailable={!props.onAnswer ? t("request.notAvailable") : undefined}
      pending={pending()}
      accepted={accepted()}
      uncertain={uncertain()}
      error={error()}
      onAnswer={(answers) => void answer(answers)}
    />
  );
}
