import type { Voice, VoiceReach, VoiceSetting } from "@vandra/app";
import {
  AgentAppPage,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
  Input,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { engineOf, formOf, savingOf, type VoiceForm } from "../../../web/src/sessions/voiceForm.ts";
import { noneReaches, reachOf } from "../../../web/src/sessions/voiceReach.ts";
import { sharedText, t } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function voiceInputsValid(form: VoiceForm) {
  if (form.engine === "off") return true;
  const fields =
    form.engine === "volc"
      ? [form.apiKey, form.accessKey, form.appKey, form.resourceId]
      : [form.token];
  const urls = form.engine === "volc" ? form.volcUrls : form.wsUrls;
  return (
    fields.every((field) => field.length <= 4096) &&
    urls.length <= 8 &&
    urls.every((url) => url.length <= 2048)
  );
}

export function VoiceSettings(props: {
  held?: Voice;
  machines?: readonly { key: string; name: string; reach?: VoiceReach }[];
  pending?: boolean;
  error?: string;
  onSave?: (setting: VoiceSetting) => Promise<void>;
  onRemove?: () => Promise<void>;
}) {
  const form = signal<VoiceForm>(formOf(props.held));
  const busy = signal(false);
  const error = signal("");
  let disposed = false;
  const edit = (change: Partial<VoiceForm>) => {
    const next = { ...form(), ...change };
    for (const key of ["apiKey", "accessKey", "appKey", "resourceId", "token"] as const)
      next[key] = next[key].slice(0, 4097);
    next.volcUrls = next.volcUrls.slice(0, 9).map((url) => url.slice(0, 2049));
    next.wsUrls = next.wsUrls.slice(0, 9).map((url) => url.slice(0, 2049));
    form.set(next);
    error.set("");
  };
  const clear = () => edit({ apiKey: "", accessKey: "", token: "" });
  cleanup(() => {
    disposed = true;
    clear();
  });
  const save = async () => {
    if (busy() || props.pending || !voiceInputsValid(form())) return;
    const saving = savingOf(form(), props.held);
    if (saving.kind === "none") {
      if (saving.missing)
        error.set(
          sharedText(
            saving.missing === "wsUrl" || saving.missing === "volcUrl"
              ? "voice.invalidUrl"
              : "voice.required",
          ),
        );
      return;
    }
    if ((saving.kind === "save" && !props.onSave) || (saving.kind === "remove" && !props.onRemove))
      return;
    busy.set(true);
    error.set("");
    try {
      if (saving.kind === "save") await props.onSave!(saving.voice);
      else await props.onRemove!();
      if (!disposed) clear();
    } catch (e) {
      if (!disposed) error.set(e instanceof Error ? e.message : String(e));
    } finally {
      if (!disposed) busy.set(false);
    }
  };
  const urls = () => (form().engine === "volc" ? form().volcUrls : form().wsUrls);
  const setUrls = (values: string[]) =>
    edit(form().engine === "volc" ? { volcUrls: values } : { wsUrls: values });
  const blocked = () => busy() || props.pending;
  return (
    <AgentAppPage title={sharedText("settings.speechRecognition")}>
      <View class="gap-4">
        <Field>
          <FieldLabel text={sharedText("voice.engine")} />
          <WorkspaceChoice
            title={sharedText("voice.engine")}
            value={form().engine}
            items={[
              { value: "off", label: sharedText("voice.off") },
              { value: "volc", label: sharedText("voice.volc") },
              { value: "ws", label: sharedText("voice.ws") },
            ]}
            disabled={blocked()}
            onValueChange={(engine) => edit({ engine: engine as VoiceForm["engine"] })}
          />
        </Field>
        <If when={form().engine === "volc"}>
          <Field>
            <FieldLabel text={sharedText("voice.signIn")} />
            <WorkspaceChoice
              title={sharedText("voice.signIn")}
              value={form().signIn}
              items={[
                { value: "key", label: sharedText("voice.signInKey") },
                { value: "access", label: sharedText("voice.signInAccess") },
              ]}
              disabled={blocked()}
              onValueChange={(signIn) => edit({ signIn: signIn as VoiceForm["signIn"] })}
            />
          </Field>
          <If when={form().signIn === "access"}>
            <Field>
              <FieldLabel text={sharedText("voice.appKey")} />
              <Input
                value={form().appKey}
                disabled={blocked()}
                onValueChange={(e) => edit({ appKey: e.value })}
              />
            </Field>
          </If>
          <Field>
            <FieldLabel
              text={sharedText(form().signIn === "key" ? "voice.apiKey" : "voice.accessKey")}
            />
            <Input
              type="password"
              value={form().signIn === "key" ? form().apiKey : form().accessKey}
              disabled={blocked()}
              onValueChange={(e) =>
                edit(form().signIn === "key" ? { apiKey: e.value } : { accessKey: e.value })
              }
            />
            <If
              when={
                engineOf(props.held) === "volc" &&
                formOf(props.held).signIn === form().signIn &&
                props.held?.volc?.keyHint
              }
            >
              <FieldDescription>
                {sharedText("voice.savedHint").replace("{hint}", props.held?.volc?.keyHint ?? "")}
              </FieldDescription>
            </If>
          </Field>
          <Field>
            <FieldLabel text={sharedText("voice.resourceId")} />
            <Input
              value={form().resourceId}
              disabled={blocked()}
              onValueChange={(e) => edit({ resourceId: e.value })}
            />
          </Field>
        </If>
        <If when={form().engine !== "off"}>
          <Field>
            <FieldLabel text={sharedText("voice.addresses")} />
            <Each of={urls()}>
              {(url, index) => (
                <View class="flex-row gap-2">
                  <Input
                    value={url()}
                    disabled={blocked()}
                    onValueChange={(e) =>
                      setUrls(urls().map((v, i) => (i === index() ? e.value : v)))
                    }
                  />
                  <Button
                    variant="outline"
                    disabled={blocked()}
                    onPress={() => setUrls(urls().filter((_, i) => i !== index()))}
                  >
                    {sharedText("voice.removeAddress")}
                  </Button>
                </View>
              )}
            </Each>
            <Button
              variant="outline"
              disabled={blocked() || urls().length >= 8}
              onPress={() => setUrls([...urls(), ""])}
            >
              {sharedText("voice.addAddress")}
            </Button>
          </Field>
        </If>
        <If when={form().engine === "ws"}>
          <Field>
            <FieldLabel text={sharedText("voice.token")} />
            <Input
              type="password"
              value={form().token}
              disabled={blocked()}
              onValueChange={(e) => edit({ token: e.value, clearToken: false })}
            />
            <If when={props.held?.ws?.tokenSet && !form().token}>
              <FieldDescription>
                {sharedText(form().clearToken ? "voice.tokenCleared" : "voice.tokenSaved")}
              </FieldDescription>
              <Button
                variant="outline"
                disabled={blocked()}
                onPress={() => edit({ clearToken: true })}
              >
                {sharedText("voice.tokenClear")}
              </Button>
            </If>
          </Field>
        </If>
        <If when={props.held && form().engine === engineOf(props.held) && props.machines?.length}>
          <Field>
            <FieldLabel text={sharedText("voice.machines")} />
            <Each of={props.machines ?? []} key={(machine) => machine.key}>
              {(machine) => {
                const at = () => reachOf(machine().reach, props.held);
                return (
                  <FieldDescription>{`${machine().name} · ${at().url === undefined ? sharedText("voice.unreached") : `${at().url || sharedText("voice.default")} · ${sharedText("voice.latency").replace("{ms}", String(at().latencyMs ?? 0))}`}`}</FieldDescription>
                );
              }}
            </Each>
            <If
              when={noneReaches(
                (props.machines ?? []).map((machine) => machine.reach),
                props.held,
              )}
            >
              <FieldError>{sharedText("voice.noneReaches")}</FieldError>
            </If>
          </Field>
        </If>
        <If when={!voiceInputsValid(form())}>
          <FieldError>{t("voice.inputLong")}</FieldError>
        </If>
        <If when={error() || props.error}>
          <FieldError>{error() || props.error}</FieldError>
        </If>
        <Button
          disabled={
            blocked() ||
            !voiceInputsValid(form()) ||
            (form().engine === "off" ? !props.onRemove : !props.onSave) ||
            (savingOf(form(), props.held).kind === "none" &&
              !(savingOf(form(), props.held) as { missing?: string }).missing)
          }
          onPress={() => void save()}
        >
          {sharedText("voice.save")}
        </Button>
      </View>
    </AgentAppPage>
  );
}
