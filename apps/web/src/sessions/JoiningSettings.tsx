import type { Remote } from "@bowl42/keywire/state";
import {
  ADMISSION,
  configureAdmission,
  decodeAdmission,
  decodePassword,
  PASSWORD,
  setPassword,
} from "@vandra/app";
import { useId, useRef, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { AdmissionFields } from "./AdmissionFields.tsx";
import {
  type ConfigForm,
  type ConfigObject,
  type ConfigSchema,
  configDefaults,
  configFieldLabel,
  configProblem,
  configurationChanged,
  removeConfigRow,
} from "./admissionForm.ts";
import { PasswordForm } from "./PasswordForm.tsx";

type Settings = ReturnType<typeof decodeAdmission>;
export function JoiningSettings({ client }: { client: Remote }) {
  const rows = useCollection(client, ADMISSION);
  const passwords = useCollection(client, PASSWORD);
  const password = passwords?.find((r) => r.id === PASSWORD);
  const enabled = password ? decodePassword(password.data).enabled : false;
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [passwordError, setPasswordError] = useState("");
  const [passwordBusy, setPasswordBusy] = useState(false);
  return (
    <AgentAppProjectSection title={t("joining.title")} className="px-4">
      <FieldGroup>
        <Field orientation="horizontal">
          <FieldLabel>{t("joining.approval")}</FieldLabel>

          <Switch checked disabled aria-label={t("joining.approval")} />
        </Field>
        <Collapsible open={passwordOpen} onOpenChange={setPasswordOpen}>
          <Field orientation="horizontal">
            <CollapsibleTrigger
              render={
                <Button
                  variant="link"
                  className="h-auto flex-1 justify-start p-0 text-foreground"
                />
              }
            >
              {t("password.title")}
            </CollapsibleTrigger>

            <Switch
              aria-label={t("password.title")}
              checked={enabled}
              disabled={passwords === undefined || passwordBusy}
              onCheckedChange={(on) => {
                setPasswordOpen(true);
                if (!on) {
                  setPasswordBusy(true);
                  setPasswordError("");
                  void setPassword(client, "")
                    .catch((e) => setPasswordError(String(e)))
                    .finally(() => setPasswordBusy(false));
                }
              }}
            />
          </Field>
          <CollapsibleContent className="py-4">
            <PasswordForm client={client} />
            {passwordError && <FieldError>{passwordError}</FieldError>}
          </CollapsibleContent>
        </Collapsible>
        {rows?.map((row) => {
          const info = decodeAdmission(row.data);
          return (
            <PluginSettings
              key={`${row.id}:${new TextDecoder().decode(info.valuesJson)}:${JSON.stringify(info.secrets)}`}
              client={client}
              info={info}
            />
          );
        })}
      </FieldGroup>
    </AgentAppProjectSection>
  );
}
function PluginSettings({ client, info }: { client: Remote; info: Settings }) {
  const schema = localizedSchema(
    info.id,
    JSON.parse(new TextDecoder().decode(info.schemaJson)) as ConfigSchema,
  );
  const held = (JSON.parse(new TextDecoder().decode(info.valuesJson)) ?? {}) as ConfigObject;
  const [form, setForm] = useState<ConfigForm>(() => ({
    values: { ...(configDefaults(schema) as ConfigObject), ...held },
    secrets: {},
  }));
  const [presence, setPresence] = useState(info.secrets);
  const [open, setOpen] = useState(false);
  const [requested, setRequested] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const formRef = useRef<HTMLFormElement>(null);
  const errorId = useId();
  const [invalidPath, setInvalidPath] = useState<string>();
  const changed = configurationChanged(form.values, held, form.secrets);
  const save = async (enabled: boolean, apply = true) => {
    if (busy) return;
    const current = apply ? form : { values: held, secrets: {} };
    const problem = apply ? configProblem(schema, current, presence, enabled) : undefined;
    if (problem) {
      const label = configFieldLabel(schema, problem);
      setError(
        label.row === undefined
          ? t("joining.invalid", label)
          : t("joining.invalidRow", { field: label.field, row: label.row }),
      );
      setInvalidPath(problem);
      requestAnimationFrame(() =>
        formRef.current
          ?.querySelector<HTMLElement>(`[data-config-path="${CSS.escape(problem)}"]`)
          ?.focus(),
      );
      setOpen(true);
      return;
    }
    setBusy(true);
    setError("");
    setInvalidPath(undefined);
    try {
      await configureAdmission(
        client,
        info.id,
        enabled,
        new TextEncoder().encode(JSON.stringify(current.values)),
        current.secrets,
      );
      if (apply) setForm((f) => ({ ...f, secrets: {} }));
      setRequested(false);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setOpen(true);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <Field orientation="horizontal">
        <CollapsibleTrigger
          render={
            <Button variant="link" className="h-auto flex-1 justify-start p-0 text-foreground" />
          }
        >
          {info.id === "oidc" ? t("joining.oidc") : info.name}
        </CollapsibleTrigger>

        <Switch
          aria-label={info.id === "oidc" ? t("joining.oidc") : info.name}
          checked={info.enabled}
          disabled={busy}
          onCheckedChange={(on) => {
            setRequested(on);
            void save(on, on);
          }}
        />
      </Field>
      {info.enabled && !info.active && (
        <FieldDescription role="status">{t("joining.inactive")}</FieldDescription>
      )}
      <CollapsibleContent className="py-4">
        <form
          ref={formRef}
          className="grid gap-4"
          onSubmit={(e) => {
            e.preventDefault();
            void save(requested || info.enabled);
          }}
        >
          <fieldset disabled={busy} className="min-w-0">
            <AdmissionFields
              schema={schema}
              invalidPath={invalidPath}
              errorId={errorId}
              value={form.values}
              form={form}
              held={presence}
              remove={(path, index) => setPresence((p) => removeConfigRow(p, path, index))}
              update={(next) => {
                setForm(next);
                setError("");
                setInvalidPath(undefined);
              }}
              change={(value) => {
                setForm((f) => ({ ...f, values: value as ConfigObject }));
                setError("");
                setInvalidPath(undefined);
              }}
            />
          </fieldset>
          {error && (
            <FieldError id={errorId} role="alert">
              {error}
            </FieldError>
          )}
          <Button
            type="submit"
            disabled={busy || (!changed && !requested && !(info.enabled && !info.active))}
          >
            {t("joining.save")}
          </Button>
        </form>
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
  const walk = (s: ConfigSchema): ConfigSchema => ({
    ...s,
    ...(s.properties
      ? {
          properties: Object.fromEntries(
            Object.entries(s.properties).map(([key, value]) => [
              key,
              {
                ...walk(value),
                ...(Object.hasOwn(labels, key)
                  ? { title: t(labels[key as keyof typeof labels]) }
                  : {}),
                ...(key === "clients"
                  ? { description: t("joining.originsHint") }
                  : key === "subjects"
                    ? { description: t("joining.subjectsHint") }
                    : {}),
              },
            ]),
          ),
        }
      : {}),
    ...(s.items ? { items: walk(s.items) } : {}),
  });
  return walk(schema);
}
