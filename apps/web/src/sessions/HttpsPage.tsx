import type { Remote } from "@bowl42/keywire/state";
import { decodeHttps, HTTPS, setHttps } from "@vandra/app";
import { type FormEvent, useMemo, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { useCollection } from "../node/hooks.ts";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { FieldsSkeleton } from "../shared/Skeletons.tsx";
import { devicesBack } from "./devicesBack.ts";
import { type HttpsErrors, type HttpsForm, listenOf, portOf, validateHttps } from "./https.ts";
import { navigate, type Route } from "./route.ts";

export function HttpsPage({
  client,
  back,
  backLabel,
}: {
  client: Remote;
  back: Route;
  backLabel?: string | undefined;
}) {
  const masked = useMasking();
  const rows = useCollection(client, HTTPS);
  const https = useMemo(() => {
    const row = rows?.find((r) => r.id === HTTPS);
    return row && decodeHttps(row.data);
  }, [rows]);
  const [draft, setDraft] = useState<HttpsForm>();
  const [errors, setErrors] = useState<HttpsErrors>({});
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const fixed = https?.fixed ?? false;
  const on = Boolean(https?.listen);
  const saved = {
    port: portOf(https?.listen ?? ""),
    certFile: https?.certFile ?? "",
    keyFile: https?.keyFile ?? "",
  };
  const form = fixed ? saved : (draft ?? saved);
  const change = async (listen: string) => {
    if (busy || fixed) return;
    setBusy(true);
    setError("");
    try {
      await setHttps(client, { listen, certFile: form.certFile, keyFile: form.keyFile });
      navigate(back);
    } catch (e) {
      setError(t("https.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  const submit = (e: FormEvent) => {
    e.preventDefault();
    const invalid = validateHttps(form);
    setErrors(invalid);
    if (Object.keys(invalid).length === 0) void change(listenOf(form.port));
  };
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={t("https.title")} back={devicesBack(back, backLabel)}>
        {rows === undefined ? (
          <FieldsSkeleton fields={3} />
        ) : (
          <form onSubmit={submit} noValidate className="grid gap-6">
            <FieldGroup>
              {(["port", "certFile", "keyFile"] as const).map((field) => (
                <Field
                  key={field}
                  orientation="responsive"
                  data-invalid={Boolean(errors[field]) || undefined}
                >
                  <FieldLabel htmlFor={`https-${field}`}>{t(`https.${field}`)}</FieldLabel>
                  <Input
                    id={`https-${field}`}
                    type={field === "port" ? "number" : masked ? "password" : "text"}
                    min={field === "port" ? 1 : undefined}
                    max={field === "port" ? 65535 : undefined}
                    step={field === "port" ? 1 : undefined}
                    value={form[field]}
                    disabled={fixed || busy}
                    autoComplete="off"
                    spellCheck={false}
                    aria-invalid={Boolean(errors[field]) || undefined}
                    aria-describedby={errors[field] ? `https-${field}-error` : undefined}
                    onChange={(e) => setDraft({ ...form, [field]: e.target.value })}
                  />
                  {errors[field] && (
                    <FieldError id={`https-${field}-error`}>{t(errors[field])}</FieldError>
                  )}
                </Field>
              ))}
            </FieldGroup>
            {fixed && <FieldDescription>{t("https.fixed")}</FieldDescription>}
            {(https?.error || error) && <FieldError>{https?.error || error}</FieldError>}
            <div className="flex gap-2">
              <Button type="submit" disabled={fixed || busy}>
                {t(on ? "https.save" : "https.turnOn")}
              </Button>
              {on && (
                <Button
                  type="button"
                  variant="outline"
                  disabled={fixed || busy}
                  onClick={() => void change("")}
                >
                  {t("https.turnOff")}
                </Button>
              )}
            </div>
          </form>
        )}
      </AgentAppPage>
    </>
  );
}
