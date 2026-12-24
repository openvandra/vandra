import type { AppCommands, Question, Request } from "@vandra/app";
import { type FormEvent, type KeyboardEvent, useEffect, useRef, useState } from "react";
import {
  AgentRequest,
  AgentRequestContent,
  AgentRequestFooter,
  AgentRequestHeader,
} from "@/components/agent-request";
import {
  Questionnaire,
  QuestionnaireChoice,
  QuestionnaireChoiceDescription,
  QuestionnaireChoices,
  QuestionnaireDescription,
  QuestionnaireError,
  QuestionnaireInput,
  QuestionnaireItem,
  QuestionnaireNavigation,
  type QuestionnaireNavigationLabels,
  QuestionnaireProgress,
  QuestionnaireTitle,
} from "@/components/ui/questionnaire";
import { t } from "../shared/messages.ts";
import { PrivateRequestError } from "../shared/PrivateError.tsx";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { useCardKeys } from "./promptKeys.ts";
import { questionsIcon } from "./Requests.tsx";

// answersOf reads a question's answer from the form: the choices picked,
// or what was typed, which is any value that is not a choice.
export function answersOf(questions: Question[], data: FormData) {
  return questions.map((q) => {
    const values = data.getAll(q.id).filter((v): v is string => typeof v === "string" && v !== "");
    const labels = new Set(q.choices.map((c) => c.label));
    const choices = values.filter((v) => labels.has(v));
    const typed = values.find((v) => !labels.has(v)) ?? "";
    return { questionId: q.id, choices: typed ? [] : choices, text: typed };
  });
}

// QuestionsRequest asks the agent's questions one at a time. Every one is
// answered, or all are declined.
export function QuestionsRequest({
  request,
  commands,
}: {
  request: Request;
  commands: AppCommands;
}) {
  const [error, setError] = useState("");
  const form = useRef<HTMLFormElement>(null);
  // A choice's number, pressed anywhere, goes to the question asked now,
  // as if pressed in it.
  useCardKeys(form, (event) => {
    if (!/^[1-9]$/.test(event.key)) return false;
    const item = form.current?.querySelector("[data-slot=questionnaire-item][data-active]");
    if (!item) return false;
    item.dispatchEvent(
      new KeyboardEvent("keydown", { key: event.key, bubbles: true, cancelable: true }),
    );
    return true;
  });
  // A choice's number on the last question, one of a single choice, sends
  // the answers, a moment after it shows chosen; on the others it goes on.
  const sending = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(sending.current), []);
  const sendOnNumber = (event: KeyboardEvent<HTMLFormElement>) => {
    clearTimeout(sending.current);
    if (!/^[1-9]$/.test(event.key) || event.metaKey || event.ctrlKey || event.altKey) return;
    const root = event.currentTarget;
    sending.current = setTimeout(() => {
      const items = root.querySelectorAll("[data-slot=questionnaire-item]:not(:disabled)");
      const last = items[items.length - 1];
      const chosen = last?.querySelector<HTMLInputElement>("input[type=radio]:checked");
      const typing = document.activeElement?.closest("input:not([type=radio]), textarea");
      if (last?.hasAttribute("data-active") && chosen && !typing) root.requestSubmit();
    }, 150);
  };
  if (request.kind.case !== "questions") return null;
  const questions = request.kind.value.questions;
  const done = async (answers: Parameters<AppCommands["answerQuestions"]>[1]) => {
    const out = await commands.answerQuestions(request.id, answers);
    if (!out.accepted) setError(t("command.rejected", { message: out.message }));
  };
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    void done(answersOf(questions, new FormData(e.currentTarget)));
  };
  const items = questions.map((q) => ({
    name: q.id,
    required: true,
    choices: q.choices.map((c) => ({ value: c.label })),
  }));
  return (
    <Questionnaire
      ref={form}
      items={items}
      onSubmit={submit}
      onKeyDown={sendOnNumber}
      shortcuts="numbers"
    >
      <AgentRequest>
        <AgentRequestHeader icon={questionsIcon} note={<GuestAttribution guest={request.guest} />}>
          {questions.length > 1
            ? t("request.questions", { n: questions.length })
            : t("request.question")}
        </AgentRequestHeader>
        <AgentRequestContent>
          {questions.map((q) => (
            <QuestionnaireItem key={q.id} name={q.id} required multiple={q.multiple}>
              <QuestionnaireTitle>{q.text || q.header}</QuestionnaireTitle>
              {q.header && q.text && (
                <QuestionnaireDescription>{q.header}</QuestionnaireDescription>
              )}
              <QuestionnaireChoices>
                {q.choices.map((c) => (
                  <QuestionnaireChoice key={c.label} value={c.label}>
                    {c.label}
                    {c.description && (
                      <QuestionnaireChoiceDescription>
                        {c.description}
                      </QuestionnaireChoiceDescription>
                    )}
                  </QuestionnaireChoice>
                ))}
                {(q.other || q.choices.length === 0) && (
                  <QuestionnaireInput
                    aria-label={t("request.other")}
                    placeholder={
                      q.choices.length
                        ? t("request.otherPlaceholder")
                        : t("request.answerPlaceholder")
                    }
                  />
                )}
              </QuestionnaireChoices>
              <QuestionnaireError />
            </QuestionnaireItem>
          ))}
        </AgentRequestContent>
        {error && <PrivateRequestError>{error}</PrivateRequestError>}
        <AgentRequestFooter>
          <QuestionnaireProgress />
          <QuestionnaireNavigation
            size="sm"
            onDecline={() => void done([])}
            labels={
              {
                decline: t("request.decline"),
                previous: t("request.previous"),
                next: t("request.next"),
                submit: t("request.submit"),
                skip: t("request.skip"),
              } satisfies QuestionnaireNavigationLabels
            }
          />
        </AgentRequestFooter>
      </AgentRequest>
    </Questionnaire>
  );
}
