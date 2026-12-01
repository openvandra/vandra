import type { Remote } from "@bowl42/keywire/state";
import { removeVoice, saveVoice, type Voice } from "@vandra/app";
import { type FormEvent, type ReactNode, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import type { NodeClient } from "../node/nodes.ts";
import { type MessageKey, t } from "../shared/messages.ts";
import { useVoice } from "./ComposerDictation.tsx";
import { VoiceAddresses, VoiceMachines } from "./VoiceAddresses.tsx";
import {
  engineOf,
  formOf,
  type Saving,
  savingOf,
  type VoiceEngine,
  type VoiceForm,
  type VolcSignIn,
} from "./voiceForm.ts";

const engines: VoiceEngine[] = ["off", "volc", "ws"];
const signIns: VolcSignIn[] = ["key", "access"];

// VoiceSettings is how the Network makes out dictated speech, set
// through client's Node for all of them.
export function VoiceSettings({ client, nodes }: { client: Remote; nodes: NodeClient[] }) {
  const voice = useVoice(client);
  // Changed elsewhere, the form starts again from what is held.
  return (
    <VoiceSettingsForm
      key={String(voice?.changedMs ?? "")}
      client={client}
      nodes={nodes}
      held={voice}
    />
  );
}

function VoiceSettingsForm({
  client,
  nodes,
  held,
}: {
  client: Remote;
  nodes: NodeClient[];
  held: Voice | undefined;
}) {
  const [form, setForm] = useState(() => formOf(held));
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const saving = savingOf(form, held);
  const missing = tried && saving.kind === "none" ? saving.missing : undefined;
  const edit = (change: Partial<VoiceForm>) => {
    setForm((f) => ({ ...f, ...change }));
    setSaved(false);
    setError("");
  };
  // The hint of a held secret, for the way of signing in it is for.
  const heldForm = formOf(held);
  const keptHint =
    engineOf(held) === "volc" && heldForm.signIn === form.signIn ? held?.volc?.keyHint : undefined;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setTried(true);
    if (saving.kind === "none" || busy) return;
    setBusy(true);
    setError("");
    const out = await run(client, saving);
    setBusy(false);
    if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
    setSaved(true);
  };

  return (
    <AgentAppProjectSection
      title={t("settings.speechRecognition")}
      description={t("settings.speechRecognitionDescription")}
    >
      <form onSubmit={submit}>
        <FieldGroup>
          <Field orientation="responsive">
            <FieldLabel>{t("voice.engine")}</FieldLabel>
            <Choice
              label={t("voice.engine")}
              value={form.engine}
              options={engines}
              name={(e) => `voice.${e}`}
              onChange={(engine) => edit({ engine })}
            />
          </Field>
          {form.engine === "volc" && (
            <>
              <Field orientation="responsive">
                <FieldLabel>{t("voice.signIn")}</FieldLabel>
                <Choice
                  label={t("voice.signIn")}
                  value={form.signIn}
                  options={signIns}
                  name={(s) => (s === "key" ? "voice.signInKey" : "voice.signInAccess")}
                  onChange={(signIn) => edit({ signIn })}
                />
              </Field>
              {form.signIn === "key" ? (
                <TextField
                  id="voice-api-key"
                  label={t("voice.apiKey")}
                  secret
                  value={form.apiKey}
                  onChange={(apiKey) => edit({ apiKey })}
                  note={keptHint && t("voice.savedHint", { hint: keptHint })}
                  error={missing === "apiKey" && t("voice.required")}
                />
              ) : (
                <>
                  <TextField
                    id="voice-app-key"
                    label={t("voice.appKey")}
                    value={form.appKey}
                    onChange={(appKey) => edit({ appKey })}
                    error={missing === "appKey" && t("voice.required")}
                  />
                  <TextField
                    id="voice-access-key"
                    label={t("voice.accessKey")}
                    secret
                    value={form.accessKey}
                    onChange={(accessKey) => edit({ accessKey })}
                    note={keptHint && t("voice.savedHint", { hint: keptHint })}
                    error={missing === "accessKey" && t("voice.required")}
                  />
                </>
              )}
              <TextField
                id="voice-resource"
                label={t("voice.resourceId")}
                value={form.resourceId}
                placeholder={t("voice.default")}
                onChange={(resourceId) => edit({ resourceId })}
              />
              <VoiceAddresses
                id="voice-volc-url"
                urls={form.volcUrls}
                placeholder={t("voice.default")}
                onChange={(volcUrls) => edit({ volcUrls })}
                error={missing === "volcUrl" && t("voice.invalidUrl")}
              />
            </>
          )}
          {form.engine === "ws" && (
            <>
              <VoiceAddresses
                id="voice-ws-url"
                urls={form.wsUrls}
                placeholder="wss://"
                onChange={(wsUrls) => edit({ wsUrls })}
                error={missing === "wsUrl" && t("voice.invalidUrl")}
              />
              <TextField
                id="voice-token"
                label={t("voice.token")}
                secret
                value={form.token}
                onChange={(token) => edit({ token, clearToken: false })}
                note={
                  engineOf(held) === "ws" &&
                  held?.ws?.tokenSet &&
                  !form.token &&
                  (form.clearToken ? (
                    t("voice.tokenCleared")
                  ) : (
                    <span className="flex items-center gap-2">
                      {t("voice.tokenSaved")}
                      <Button
                        type="button"
                        variant="link"
                        size="xs"
                        className="h-auto p-0"
                        onClick={() => edit({ clearToken: true })}
                      >
                        {t("voice.tokenClear")}
                      </Button>
                    </span>
                  ))
                }
              />
            </>
          )}
          {held && form.engine === engineOf(held) && <VoiceMachines nodes={nodes} held={held} />}
          {error && <FieldError>{error}</FieldError>}
          <div className="flex items-center gap-3">
            <Button
              type="submit"
              size="sm"
              disabled={busy || (saving.kind === "none" && !saving.missing)}
            >
              {t("voice.save")}
            </Button>
            {saved && (
              <span role="status" className="text-muted-foreground text-sm">
                {t("voice.saved")}
              </span>
            )}
          </div>
        </FieldGroup>
      </form>
    </AgentAppProjectSection>
  );
}

function run(client: Remote, saving: Exclude<Saving, { kind: "none" }>) {
  return saving.kind === "remove" ? removeVoice(client) : saveVoice(client, saving.voice);
}

function Choice<T extends string>({
  label,
  value,
  options,
  name,
  onChange,
}: {
  label: string;
  value: T;
  options: T[];
  name: (option: T) => MessageKey;
  onChange: (value: T) => void;
}) {
  return (
    <ToggleGroup
      size="sm"
      variant="outline"
      spacing={0}
      aria-label={label}
      value={[value]}
      onValueChange={(v: string[]) => {
        if (v[0]) onChange(v[0] as T);
      }}
    >
      {options.map((o) => (
        <ToggleGroupItem key={o} value={o}>
          {t(name(o))}
        </ToggleGroupItem>
      ))}
    </ToggleGroup>
  );
}

function TextField({
  id,
  label,
  value,
  onChange,
  placeholder,
  secret = false,
  note,
  error,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  placeholder?: string;
  secret?: boolean;
  note?: ReactNode;
  error?: string | false;
}) {
  return (
    <Field orientation="responsive" {...(error ? { "data-invalid": true } : {})}>
      <FieldLabel htmlFor={id}>{label}</FieldLabel>
      <Input
        id={id}
        type={secret ? "password" : "text"}
        value={value}
        placeholder={placeholder}
        autoComplete="off"
        spellCheck={false}
        aria-invalid={error ? true : undefined}
        onChange={(e) => onChange(e.target.value)}
      />
      {error ? (
        <FieldError>{error}</FieldError>
      ) : (
        note && <FieldDescription>{note}</FieldDescription>
      )}
    </Field>
  );
}
