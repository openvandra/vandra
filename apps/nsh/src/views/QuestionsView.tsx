import type { Request } from "@vandra/app";
import {
  AgentRequest,
  AgentRequestError,
  Questionnaire,
  QuestionnaireActions,
  type QuestionnaireAnswer,
  QuestionnaireChoice,
  QuestionnaireChoiceDescription,
  QuestionnaireChoices,
  QuestionnaireDescription,
  QuestionnaireError,
  QuestionnaireInput,
  QuestionnaireItem,
  QuestionnaireNavigation,
  QuestionnaireProgress,
  QuestionnaireTitle,
  Text,
} from "agentui/native";
import { signal } from "nsh";
import { t } from "./messages.ts";
import { type QuestionResponse, questionAnswers } from "./questionAnswers.ts";

type QuestionsViewProps = {
  request: Request;
  connected: boolean;
  unavailable?: string;
  pending: boolean;
  accepted: boolean;
  uncertain: boolean;
  error: string;
  onAnswer: (answers: QuestionResponse[]) => void;
};

export function QuestionsView(props: QuestionsViewProps) {
  return (
    <Each of={[props.request]} key={(request) => request.id}>
      {(request) => <QuestionsCard {...props} request={request()} />}
    </Each>
  );
}

function QuestionsCard(props: QuestionsViewProps) {
  const draft = signal<QuestionnaireAnswer[]>([]);
  const questions = () =>
    props.request.kind.case === "questions" ? props.request.kind.value.questions : [];
  const available = () =>
    props.connected &&
    !props.unavailable &&
    !props.pending &&
    !props.accepted &&
    !props.uncertain &&
    !props.request.answer;
  return (
    <AgentRequest
      title={questions().length === 1 ? t("request.question") : t("request.questions")}
      decision={props.request.answer ? { summary: t("request.recorded") } : undefined}
      waiting={props.accepted ? { summary: t("request.waiting") } : undefined}
    >
      <If
        when={available() && questions().length > 0}
        else={
          <If when={!props.request.answer && !props.accepted}>
            <Text tone="muted">
              {props.unavailable
                ? props.unavailable
                : questions().length === 0
                  ? t("request.empty")
                  : props.uncertain
                    ? t("request.unconfirmed")
                    : props.pending
                      ? t("request.sending")
                      : t("request.offline")}
            </Text>
          </If>
        }
      >
        <Questionnaire
          items={questions().map((question) => ({
            name: question.id,
            required: true,
            multiple: question.multiple,
          }))}
          defaultAnswers={draft()}
          onValueChange={({ answers }) => draft.set(answers)}
          onSubmit={({ answers }) =>
            props.onAnswer(
              questionAnswers(
                questions(),
                Object.fromEntries(answers.map(({ name, values }) => [name, values])),
              ),
            )
          }
          shortcuts="numbers"
        >
          <Each of={questions()} key={(question) => question.id}>
            {(question) => (
              <QuestionnaireItem name={question().id}>
                <QuestionnaireTitle>{question().text || question().header}</QuestionnaireTitle>
                <If when={question().header && question().text}>
                  <QuestionnaireDescription>{question().header}</QuestionnaireDescription>
                </If>
                <QuestionnaireChoices label={question().text || question().header}>
                  <Each of={question().choices} key={(choice) => choice.label}>
                    {(choice) => (
                      <QuestionnaireChoice
                        testID={`question-${question().id}-${choice().label}`}
                        value={choice().label}
                        label={choice().label}
                      >
                        <If when={choice().description}>
                          <QuestionnaireChoiceDescription>
                            {choice().description}
                          </QuestionnaireChoiceDescription>
                        </If>
                      </QuestionnaireChoice>
                    )}
                  </Each>
                  <If when={question().other || question().choices.length === 0}>
                    <QuestionnaireInput
                      label={t("request.other")}
                      placeholder={t(
                        question().choices.length
                          ? "request.otherPlaceholder"
                          : "request.answerPlaceholder",
                      )}
                    />
                  </If>
                </QuestionnaireChoices>
                <QuestionnaireError />
              </QuestionnaireItem>
            )}
          </Each>
          <QuestionnaireProgress />
          <QuestionnaireActions>
            <QuestionnaireNavigation
              declinable
              onDecline={() => props.onAnswer([])}
              labels={{
                decline: t("request.decline"),
                previous: t("request.previous"),
                next: t("request.next"),
                submit: t("request.submit"),
                skip: t("request.skip"),
              }}
            />
          </QuestionnaireActions>
        </Questionnaire>
      </If>
      <If when={props.error}>
        <AgentRequestError>{props.error}</AgentRequestError>
      </If>
    </AgentRequest>
  );
}
