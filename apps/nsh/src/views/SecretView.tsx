import type { Request, SecretField } from "@vandra/app";
import {
  AgentRequest,
  AgentRequestError,
  AgentRequestTitle,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
  Text,
  Textarea,
} from "agentui/native";
import { cleanup, effect, openUrl, signal, View } from "nsh";
import { secretPage, secretProblem } from "../client/secret-request.ts";
import { GuestAttribution } from "./GuestAttribution.tsx";
import { t } from "./messages.ts";

// SecretView asks the reader for values only they have. They are held by this
// card alone while it is typed into, and gone once given, or the card closes.
export function SecretView(props: {
  request: Request;
  connected: boolean;
  pending: boolean;
  accepted: boolean;
  uncertain: boolean;
  error: string;
  // null declines.
  onAnswer: (values: Record<string, string> | null) => void;
}) {
  const values = signal<Record<string, string>>({});
  const shown = signal<Record<string, boolean>>({});
  const linkError = signal("");
  const asked = () => (props.request.kind.case === "secret" ? props.request.kind.value : undefined);
  const fields = () => asked()?.fields ?? [];
  const page = () => secretPage(asked()?.url ?? "");
  const value = (field: SecretField) => values()[field.name] ?? "";
  const over = () => props.accepted || props.uncertain || !!props.request.answer;
  const disabled = () => !props.connected || props.pending || over();
  const ready = () =>
    fields().length > 0 && fields().every((field) => !secretProblem(field, value(field)));
  const problem = (field: SecretField) => {
    const why = secretProblem(field, value(field));
    return why === "lines" || why === "long" ? t(`secret.${why}`) : "";
  };
  const type = (field: SecretField, text: string) =>
    values.set({ ...values(), [field.name]: text });
  effect(() => {
    if (over()) values.set({});
  });
  cleanup(() => values.set({}));
  const title = () => t("secret.title").replace("{label}", asked()?.label ?? "");
  return (
    <AgentRequest
      testID="secret-request"
      title={title()}
      description={asked()?.reason}
      icon="SquareLock02"
      header={
        props.request.guest ? (
          <View class="flex-row items-center gap-2">
            <AgentRequestTitle>{title()}</AgentRequestTitle>
            <GuestAttribution guest={props.request.guest} />
          </View>
        ) : undefined
      }
      decision={props.request.answer ? { summary: t("request.recorded") } : undefined}
      waiting={props.accepted ? { summary: t("request.waiting") } : undefined}
      actions={[
        {
          label: t("secret.decline"),
          testID: "secret-decline",
          variant: "ghost",
          disabled: disabled(),
        },
        { label: t("secret.save"), testID: "secret-save", disabled: disabled() || !ready() },
      ]}
      onAction={({ index }) => {
        if (disabled()) return;
        if (index === 0) props.onAnswer(null);
        else if (index === 1 && ready()) props.onAnswer(values());
      }}
    >
      <View class="gap-3">
        <If when={page()}>
          <Button
            testID="secret-page"
            variant="outline"
            size="sm"
            class="self-start"
            onPress={() => {
              linkError.set("");
              void openUrl(page()?.href ?? "")
                .then((result) => {
                  if (!result.opened) linkError.set("No application could open this link.");
                })
                .catch((cause) => linkError.set(String(cause)));
            }}
          >
            {t("secret.open").replace("{host}", page()?.host ?? "")}
          </Button>
        </If>
        <If when={linkError()}>
          <Text tone="muted">{linkError()}</Text>
        </If>
        <Each of={fields()} key={(field) => field.name}>
          {(field) => (
            <Field>
              <FieldLabel text={field().label || field().name} />
              <If
                when={field().multiline}
                else={
                  <InputGroup>
                    <InputGroupInput
                      testID={`secret-${field().name}`}
                      accessibilityLabel={field().label || field().name}
                      type={field().shown || shown()[field().name] ? "text" : "password"}
                      autoCapitalize="none"
                      autoCorrect="off"
                      value={value(field())}
                      disabled={disabled()}
                      onValueChange={(event) => type(field(), event.value)}
                    />
                    <If when={!field().shown}>
                      <InputGroupAddon align="inline-end">
                        <InputGroupButton
                          testID={`secret-show-${field().name}`}
                          onPress={() =>
                            shown.set({ ...shown(), [field().name]: !shown()[field().name] })
                          }
                        >
                          {t(shown()[field().name] ? "secret.hide" : "secret.show")}
                        </InputGroupButton>
                      </InputGroupAddon>
                    </If>
                  </InputGroup>
                }
              >
                <Textarea
                  testID={`secret-${field().name}`}
                  autoCapitalize="none"
                  autoCorrect="off"
                  value={value(field())}
                  disabled={disabled()}
                  onChange={(event) => type(field(), event.value)}
                />
              </If>
              <If when={problem(field())}>
                <FieldError>{problem(field())}</FieldError>
              </If>
            </Field>
          )}
        </Each>
        <FieldDescription>
          {t(asked()?.reference ? "secret.reference" : "secret.private")}
        </FieldDescription>
        <If when={props.error}>
          <AgentRequestError>{props.error}</AgentRequestError>
        </If>
      </View>
    </AgentRequest>
  );
}
