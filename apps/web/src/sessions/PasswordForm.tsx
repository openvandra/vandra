import type { Remote } from "@bowl42/keywire/state";
import { decodePassword, PASSWORD, setPassword } from "@vandra/app";
import { type FormEvent, useState } from "react";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { FieldsSkeleton } from "../shared/Skeletons.tsx";
import { passwordProblem } from "./password.ts";

export function PasswordForm({ client }: { client: Remote }) {
  const rows = useCollection(client, PASSWORD);
  const row = rows?.find((r) => r.id === PASSWORD);
  const on = row ? decodePassword(row.data).enabled : false;
  const [typed, setTyped] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const save = async (password: string) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await setPassword(client, password);
      setTyped("");
    } catch (e) {
      setError(t("password.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const problem = passwordProblem(typed);
    if (problem) setError(t(problem));
    else void save(typed);
  };
  return rows === undefined ? (
    <FieldsSkeleton />
  ) : (
    <form className="grid max-w-sm gap-3" onSubmit={submit}>
      <Field data-invalid={!!error || undefined}>
        <Input
          type="password"
          name="new-password"
          autoComplete="new-password"
          aria-label={on ? t("password.new") : t("password.label")}
          placeholder={on ? t("password.new") : t("password.label")}
          value={typed}
          aria-invalid={!!error || undefined}
          onChange={(e) => {
            setTyped(e.target.value);
            setError("");
          }}
        />
        {error && <FieldError>{error}</FieldError>}
      </Field>
      <div className="flex gap-2">
        <Button type="submit" disabled={!typed || busy}>
          {on ? t("password.change") : t("password.turnOn")}
        </Button>
        {on && (
          <Button type="button" variant="outline" disabled={busy} onClick={() => void save("")}>
            {t("password.turnOff")}
          </Button>
        )}
      </div>
    </form>
  );
}
