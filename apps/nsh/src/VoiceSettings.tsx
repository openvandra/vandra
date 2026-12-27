import type { Voice, VoiceSetting } from "@vandra/app";
import {
  AgentAppPage,
  Button,
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Switch,
  ToggleGroup,
  ToggleGroupItem,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import {
  formOf,
  savingOf,
  type VoiceEngine,
  type VoiceForm,
} from "../../web/src/sessions/voiceForm.ts";
import type { TrackedCommand } from "./client/device-commands.ts";
import { FieldFill } from "./views/FieldRow.tsx";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";

export function VoiceSettings(props: {
  held?: Voice;
  command?: TrackedCommand<"save" | "remove">;
  available: boolean;
  onSave: (value?: VoiceSetting) => Promise<void>;
  onCheck: () => Promise<void>;
}) {
  const form = signal(formOf(props.held));
  const error = signal("");
  const busy = () =>
    !props.available || props.command?.phase === "pending" || props.command?.phase === "uncertain";
  const changed = () => JSON.stringify(form()) !== JSON.stringify(formOf(props.held));
  const canSave = () => {
    const saving = savingOf(form(), props.held);
    return changed() && (saving.kind !== "none" || !!saving.missing);
  };
  const edit = (next: Partial<VoiceForm>) => {
    form.set({ ...form(), ...next });
    error.set("");
  };
  cleanup(() => {
    form.set({ ...form(), apiKey: "", accessKey: "", token: "" });
  });
  const input = (
    key: "apiKey" | "appKey" | "accessKey" | "resourceId" | "token",
    label: string,
    masked = false,
  ) => (
    <Field orientation="responsive">
      <FieldLabel text={label} />
      <Input
        testID={`voice-${key}`}
        type={masked ? "password" : "text"}
        value={form()[key]}
        onValueChange={(e) => edit({ [key]: e.value })}
      />
    </Field>
  );
  return (
    <AgentAppPage title="Speech recognition">
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel text="Engine" />
          <ToggleGroup
            value={[form().engine]}
            onValueChange={({ value }) => {
              if (value[0]) edit({ engine: value[0] as VoiceEngine });
            }}
            accessibilityLabel="Engine"
            variant="outline"
            size="sm"
          >
            <Each
              of={[
                { id: "off", label: "Off" },
                { id: "volc", label: "Volcengine" },
                { id: "ws", label: "WebSocket" },
              ]}
            >
              {(option) => (
                <ToggleGroupItem
                  testID={`voice-engine-${option().id}`}
                  value={option().id}
                  disabled={busy()}
                >
                  {option().label}
                </ToggleGroupItem>
              )}
            </Each>
          </ToggleGroup>
        </Field>
        <If when={form().engine === "volc"}>
          <Field orientation="responsive">
            <FieldLabel text="Sign in with" />
            <FieldFill>
              <WorkspaceChoice
                field
                class="w-full"
                title="Sign in with"
                value={form().signIn}
                items={[
                  { value: "key", label: "API key" },
                  { value: "access", label: "App key and access key" },
                ]}
                onValueChange={(value) => edit({ signIn: value as "key" | "access" })}
              />
            </FieldFill>
          </Field>
          <If
            when={form().signIn === "key"}
            else={
              <>
                {input("appKey", "App key")}
                {input("accessKey", "Access key", true)}
              </>
            }
          >
            {input("apiKey", "API key", true)}
          </If>
          {input("resourceId", "Resource ID")}
        </If>
        <If when={form().engine !== "off"}>
          <Field orientation="responsive">
            <FieldLabel text="Addresses, separated by commas" />
            <Input
              testID="voice-addresses"
              value={(form().engine === "ws" ? form().wsUrls : form().volcUrls).join(", ")}
              onValueChange={(e) =>
                edit(
                  form().engine === "ws"
                    ? { wsUrls: e.value.split(",").slice(0, 8) }
                    : { volcUrls: e.value.split(",").slice(0, 8) },
                )
              }
            />
          </Field>
        </If>
        <If when={form().engine === "ws"}>
          {input("token", "Token (leave empty to keep the saved token)", true)}
          <Field orientation="horizontal">
            <FieldLabel text="Remove saved token" />
            <Switch
              checked={form().clearToken}
              onCheckedChange={(e) => edit({ clearToken: e.checked })}
            />
          </Field>
        </If>
        <If when={error()}>
          <FieldError>{error()}</FieldError>
        </If>
        <If when={props.command?.phase === "uncertain"}>
          <FieldError>Outcome unknown</FieldError>
          <Button
            disabled={!props.available}
            onPress={() => void props.onCheck().catch((cause) => error.set(String(cause)))}
          >
            Check again
          </Button>
        </If>
        <View class="flex-row">
          <Button
            testID="voice-save"
            size="sm"
            disabled={busy() || !canSave()}
            onPress={() => {
              if (busy() || !canSave()) return;
              const next = savingOf(form(), props.held);
              if (next.kind === "none") {
                if (next.missing) error.set(`Check ${next.missing}.`);
                return;
              }
              void props
                .onSave(next.kind === "save" ? next.voice : undefined)
                .then(() => edit({ apiKey: "", accessKey: "", token: "", clearToken: false }))
                .catch((cause) => error.set(String(cause)));
            }}
          >
            Save
          </Button>
        </View>
      </FieldGroup>
    </AgentAppPage>
  );
}
