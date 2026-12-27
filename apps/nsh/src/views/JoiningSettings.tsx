import { Uncertain } from "@openvandra/keywire/state";
import type { AdmissionSettings, Password } from "@vandra/app";
import {
  AgentAppProjectSection,
  Button,
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Switch,
  Text,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import {
  type ConfigForm,
  type ConfigObject,
  type ConfigSchema,
  configDefaults,
  configFieldLabel,
  configProblem,
  configurationChanged,
} from "../../../web/src/sessions/admissionForm.ts";
import { AdmissionFields } from "./AdmissionFields.tsx";
import { sharedText } from "./messages.ts";
import { PasswordForm } from "./PasswordPage.tsx";

export function JoiningSettings(props: {
  methods?: readonly AdmissionSettings[];
  password?: Password;
  pending?: boolean;
  actions?: ReadonlySet<string>;
  onPasswordChange?: (password: string) => Promise<void>;
  onConfigure?: (
    id: string,
    enabled: boolean,
    values: Uint8Array,
    secrets: Record<string, string>,
  ) => Promise<AdmissionSettings>;
}) {
  return (
    <AgentAppProjectSection title={sharedText("joining.title")}>
      <FieldGroup>
        <Field orientation="horizontal">
          <FieldLabel class="flex-1">{sharedText("joining.approval")}</FieldLabel>
          <Switch accessibilityLabel={sharedText("joining.approval")} checked disabled />
        </Field>
        <PasswordJoining
          password={props.password}
          pending={props.pending}
          saving={props.actions?.has("password:save")}
          clearing={props.actions?.has("password:clear")}
          onChange={props.onPasswordChange}
        />
        <If when={props.methods} else={<Text tone="muted">{sharedText("session.loading")}</Text>}>
          <Each
            of={props.methods ?? []}
            key={(method) =>
              `${method.id}:${new TextDecoder().decode(method.valuesJson)}:${JSON.stringify(method.secrets)}`
            }
          >
            {(method) => (
              <AdmissionMethod
                info={method()}
                pending={props.pending || props.actions?.has(`joining:${method().id}`)}
                onConfigure={props.onConfigure}
              />
            )}
          </Each>
        </If>
      </FieldGroup>
    </AgentAppProjectSection>
  );
}

function PasswordJoining(props: {
  password?: Password;
  pending?: boolean;
  saving?: boolean;
  clearing?: boolean;
  onChange?: (password: string) => Promise<void>;
}) {
  const open = signal(false);
  const busy = signal(false);
  const error = signal("");
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });
  const submit = async () => {
    if (!props.onChange || busy() || props.pending || props.saving || props.clearing) return;
    busy.set(true);
    error.set("");
    try {
      await props.onChange("");
    } finally {
      if (!disposed) busy.set(false);
    }
  };
  const toggle = async (checked: boolean) => {
    open.set(true);
    if (checked) return;
    try {
      await submit();
    } catch (cause) {
      if (!disposed && !(cause instanceof Uncertain))
        error.set(cause instanceof Error ? cause.message : String(cause));
    }
  };
  return (
    <Collapsible open={open()} onOpenChange={({ open: next }) => open.set(next)}>
      <Field orientation="horizontal">
        <CollapsibleTrigger class="flex-1 justify-start">
          {sharedText("password.title")}
        </CollapsibleTrigger>
        <Switch
          accessibilityLabel={sharedText("password.title")}
          checked={!!props.password?.enabled}
          disabled={
            !props.password ||
            !props.onChange ||
            !!props.pending ||
            !!props.saving ||
            !!props.clearing ||
            busy()
          }
          onCheckedChange={(event) => void toggle(event.checked)}
        />
      </Field>
      <CollapsibleContent class="py-4">
        <PasswordForm
          password={props.password}
          pending={props.pending}
          saving={props.saving}
          clearing={props.clearing || busy()}
          error={error()}
          onChange={props.onChange}
        />
      </CollapsibleContent>
    </Collapsible>
  );
}

function AdmissionMethod(props: {
  info: AdmissionSettings;
  pending?: boolean;
  onConfigure?: (
    id: string,
    enabled: boolean,
    values: Uint8Array,
    secrets: Record<string, string>,
  ) => Promise<AdmissionSettings>;
}) {
  const schema = localizedSchema(
    props.info.id,
    JSON.parse(new TextDecoder().decode(props.info.schemaJson)) as ConfigSchema,
  );
  const held = (JSON.parse(new TextDecoder().decode(props.info.valuesJson)) ?? {}) as ConfigObject;
  const form = signal<ConfigForm>({
    values: { ...(configDefaults(schema) as ConfigObject), ...held },
    secrets: {},
  });
  const presence = signal({ ...props.info.secrets });
  const open = signal(false);
  const busy = signal(false);
  const requested = signal(false);
  const error = signal("");
  let disposed = false;
  cleanup(() => {
    disposed = true;
    form.set({ values: {}, secrets: {} });
  });
  const blocked = () => busy() || props.pending || !props.onConfigure;
  const save = async (enabled: boolean, apply: boolean) => {
    if (blocked() || !props.onConfigure) return;
    const current = apply ? form() : { values: held, secrets: {} };
    const problem = apply ? configProblem(schema, current, presence(), enabled) : undefined;
    if (problem) {
      const field = configFieldLabel(schema, problem);
      error.set(
        field.row === undefined
          ? sharedText("joining.invalid").replace("{field}", field.field)
          : sharedText("joining.invalidRow")
              .replace("{field}", field.field)
              .replace("{row}", String(field.row)),
      );
      open.set(true);
      return;
    }
    busy.set(true);
    error.set("");
    try {
      const updated = await props.onConfigure(
        props.info.id,
        enabled,
        new TextEncoder().encode(JSON.stringify(current.values)),
        current.secrets,
      );
      if (!disposed) {
        presence.set(updated.secrets);
        form.set({ ...form(), secrets: {} });
        requested.set(false);
      }
    } catch (cause) {
      if (!disposed && !(cause instanceof Uncertain)) {
        error.set(cause instanceof Error ? cause.message : String(cause));
        open.set(true);
      }
    } finally {
      if (!disposed) busy.set(false);
    }
  };
  const name = props.info.id === "oidc" ? sharedText("joining.oidc") : props.info.name;
  return (
    <Collapsible open={open()} onOpenChange={({ open: next }) => open.set(next)}>
      <Field orientation="horizontal">
        <CollapsibleTrigger class="flex-1 justify-start">{name}</CollapsibleTrigger>
        <Switch
          accessibilityLabel={name}
          checked={props.info.enabled}
          disabled={blocked()}
          onCheckedChange={(event) => {
            requested.set(event.checked);
            void save(event.checked, event.checked);
          }}
        />
      </Field>
      <If when={props.info.enabled && !props.info.active}>
        <FieldDescription>{sharedText("joining.inactive")}</FieldDescription>
      </If>
      <CollapsibleContent class="py-4">
        <View class="gap-4">
          <AdmissionFields
            schema={schema}
            value={form().values}
            path=""
            form={form()}
            presence={presence()}
            disabled={blocked()}
            onChange={(values) => {
              form.set({ ...form(), values: values as ConfigObject });
              error.set("");
            }}
            onForm={(next) => {
              form.set(next);
              error.set("");
            }}
            onPresence={presence.set}
          />
          <If when={error()}>
            <FieldError>{error()}</FieldError>
          </If>
          <Button
            class="self-start"
            disabled={
              blocked() ||
              (!configurationChanged(form().values, held, form().secrets) &&
                !requested() &&
                !(props.info.enabled && !props.info.active))
            }
            onPress={() => void save(requested() || props.info.enabled, true)}
          >
            {sharedText("joining.save")}
          </Button>
        </View>
      </CollapsibleContent>
    </Collapsible>
  );
}

function localizedSchema(id: string, schema: ConfigSchema): ConfigSchema {
  if (id !== "oidc") return schema;
  const labels = {
    origin: "joining.origin",
    clients: "joining.clients",
    providers: "joining.providers",
    id: "joining.providerId",
    name: "joining.displayName",
    issuer: "joining.issuer",
    clientId: "joining.clientId",
    subjects: "joining.subjects",
    clientSecret: "joining.clientSecret",
  } as const;
  const walk = (node: ConfigSchema): ConfigSchema => ({
    ...node,
    ...(node.properties
      ? {
          properties: Object.fromEntries(
            Object.entries(node.properties).map(([key, child]) => [
              key,
              {
                ...walk(child),
                ...(Object.hasOwn(labels, key)
                  ? { title: sharedText(labels[key as keyof typeof labels]) }
                  : {}),
                ...(key === "clients"
                  ? { description: sharedText("joining.originsHint") }
                  : key === "subjects"
                    ? { description: sharedText("joining.subjectsHint") }
                    : {}),
              },
            ]),
          ),
        }
      : {}),
    ...(node.items ? { items: walk(node.items) } : {}),
  });
  return walk(schema);
}
