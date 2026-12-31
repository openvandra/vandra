import type { ProviderSignInFollow } from "@vandra/app";
import { Button, FieldError, Input, Text } from "agentui/native";
import { cleanup, effect, openUrl, signal, View } from "nsh";
import { providerSignIn, type SignInState, validSignInCode } from "../client/provider-sign-in.ts";
import { sharedText, t } from "./messages.ts";

export function ProviderSignIn(props: {
  open: () => Promise<ProviderSignInFollow>;
  disabled: boolean;
  signedIn: boolean;
  onBusy: (busy: boolean) => void;
}) {
  const state = signal<SignInState>({ phase: "idle" });
  const code = signal("");
  const linkError = signal(false);
  const flow = providerSignIn(props.open, (next) => {
    code.set("");
    linkError.set(false);
    state.set(next);
    props.onBusy(next.phase !== "idle" && next.phase !== "failed");
  });
  cleanup(flow.cancel);
  effect(() => {
    if (props.disabled) flow.cancel();
  });
  const link = () => {
    const current = state();
    return "link" in current ? current.link : undefined;
  };
  async function browse() {
    const current = link();
    if (!current) return;
    const opened = await openUrl(current.href)
      .then((result) => result.opened)
      .catch(() => false);
    if (link() === current) linkError.set(!opened);
  }
  return (
    <View class="gap-2">
      <If when={state().phase === "failed" || linkError()}>
        <FieldError>{sharedText("providers.signInFailedGeneric")}</FieldError>
      </If>
      <If when={state().phase === "starting"}>
        <Text>{sharedText("providers.signInStarting")}</Text>
      </If>
      <If when={state().phase === "challenge"}>
        <Text size="sm">{sharedText("providers.signInStepOpen")}</Text>
      </If>
      <If when={link()}>
        <Button variant="outline" onPress={browse}>
          {link()?.host}
        </Button>
      </If>
      <If when={state().phase === "challenge"}>
        <Input
          type="password"
          placeholder={sharedText("providers.signInCodePlaceholder")}
          value={code()}
          onValueChange={(e) => code.set(e.value.slice(0, 4097))}
        />
        <If when={code().trim() && !validSignInCode(code())}>
          <FieldError>{t("providers.inputLong")}</FieldError>
        </If>
        <Button disabled={!validSignInCode(code())} onPress={() => void flow.submit(code())}>
          {sharedText("providers.signInSubmit")}
        </Button>
      </If>
      <If when={state().phase === "submitting"}>
        <Text>{sharedText("providers.signInSubmitting")}</Text>
      </If>
      <If
        when={state().phase === "idle" || state().phase === "failed"}
        else={
          <Button variant="ghost" onPress={flow.cancel}>
            {sharedText("dialog.cancel")}
          </Button>
        }
      >
        <Button disabled={props.disabled} onPress={() => void flow.start()}>
          {sharedText(props.signedIn ? "providers.reSignIn" : "providers.accountSignIn")}
        </Button>
      </If>
    </View>
  );
}
