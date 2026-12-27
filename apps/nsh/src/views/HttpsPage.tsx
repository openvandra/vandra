import type { Https } from "@vandra/app";
import {
  AgentAppPage,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Text,
} from "agentui/native";
import { signal, View } from "nsh";
import {
  type HttpsForm,
  listenOf,
  portOf,
  validateHttps,
} from "../../../web/src/sessions/https.ts";
import { sharedText, t } from "./messages.ts";

export function httpsInputsValid(form: HttpsForm) {
  return [form.port, form.certFile, form.keyFile].every((value) => value.length <= 4096);
}

export function HttpsPage(props: {
  https?: Https;
  pending?: boolean;
  error?: string;
  onChange?: (value: { listen: string; certFile: string; keyFile: string }) => void;
}) {
  const draft = signal<HttpsForm | undefined>();
  const attempted = signal(false);
  const saved = (): HttpsForm => ({
    port: portOf(props.https?.listen ?? ""),
    certFile: props.https?.certFile ?? "",
    keyFile: props.https?.keyFile ?? "",
  });
  const form = () => (props.https?.fixed ? saved() : (draft() ?? saved()));
  const errors = () => (attempted() ? validateHttps(form()) : {});
  const change = (field: keyof HttpsForm, value: string) =>
    draft.set({ ...form(), [field]: value.slice(0, 4097) });
  const submit = () => {
    attempted.set(true);
    if (!disabled() && httpsInputsValid(form()) && !Object.keys(validateHttps(form())).length)
      props.onChange?.({
        listen: listenOf(form().port),
        certFile: form().certFile,
        keyFile: form().keyFile,
      });
  };
  const disabled = () => !props.onChange || props.pending || props.https?.fixed;
  return (
    <AgentAppPage title={sharedText("https.title")}>
      <If when={props.https} else={<Text tone="muted">{sharedText("session.loading")}</Text>}>
        <FieldGroup>
          <Each of={["port", "certFile", "keyFile"] as const}>
            {(field) => (
              <Field orientation="responsive">
                <FieldLabel text={sharedText(`https.${field()}`)} />
                <Input
                  testID={`https-${field()}`}
                  value={form()[field()]}
                  disabled={disabled()}
                  onValueChange={(event) => change(field(), event.value)}
                />
                <If when={errors()[field()]}>
                  <FieldError>{sharedText(errors()[field()]!)}</FieldError>
                </If>
              </Field>
            )}
          </Each>
        </FieldGroup>
        <If when={!httpsInputsValid(form())}>
          <FieldError>{t("https.inputLong")}</FieldError>
        </If>
        <If when={props.https?.fixed}>
          <FieldDescription>{sharedText("https.fixed")}</FieldDescription>
        </If>
        <If when={props.https?.error || props.error}>
          <FieldError>{props.https?.error || props.error}</FieldError>
        </If>
        <View class="flex-row gap-2">
          <Button
            testID="https-save"
            disabled={disabled() || !httpsInputsValid(form())}
            onPress={submit}
          >
            {sharedText(props.https?.listen ? "https.save" : "https.turnOn")}
          </Button>
          <If when={props.https?.listen}>
            <Button
              variant="outline"
              disabled={disabled() || !httpsInputsValid(form())}
              onPress={() => {
                if (!disabled() && httpsInputsValid(form()))
                  props.onChange?.({
                    listen: "",
                    certFile: form().certFile,
                    keyFile: form().keyFile,
                  });
              }}
            >
              {sharedText("https.turnOff")}
            </Button>
          </If>
        </View>
      </If>
    </AgentAppPage>
  );
}
