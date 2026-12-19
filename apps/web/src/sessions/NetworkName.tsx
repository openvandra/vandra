import type { Remote } from "@bowl42/keywire/state";
import { renameNetwork } from "@vandra/app";
import { useId, useState } from "react";
import { AgentAppSidebarTitle } from "@/components/agent-app/agent-app-sidebar";
import { FieldDialog } from "@/components/field-dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { useMasking } from "../shared/Masked.tsx";
import { placeholder } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { validateNetworkName } from "./networkName.ts";

// NetworkName is the Network's name atop the sidebar, which renames it.
export function NetworkName({ name, client }: { name: string | undefined; client: Remote }) {
  const id = useId();
  const masked = useMasking();
  const [open, setOpen] = useState(false);
  const [value, setValue] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const save = async () => {
    const invalid = validateNetworkName(value);
    if (invalid) return setError(t(invalid));
    setError("");
    setSaving(true);
    try {
      await renameNetwork(client, value);
      setOpen(false);
    } catch (error) {
      setError(
        t("network.failed", { error: error instanceof Error ? error.message : String(error) }),
      );
    } finally {
      setSaving(false);
    }
  };
  return (
    <>
      <AgentAppSidebarTitle
        aria-label={t("network.rename")}
        onClick={() => {
          setValue(name ?? "");
          setError("");
          setOpen(true);
        }}
      >
        {name ? (masked ? placeholder : name) : t("app.title")}
      </AgentAppSidebarTitle>
      <FieldDialog
        open={open}
        onOpenChange={setOpen}
        title={t("network.rename")}
        onSave={() => void save()}
        pending={saving}
        labels={{ save: t("dialog.save"), cancel: t("dialog.cancel") }}
      >
        <Field data-invalid={!!error}>
          <FieldLabel htmlFor={id}>{t("network.name")}</FieldLabel>
          <Input
            type={masked ? "password" : "text"}
            id={id}
            value={value}
            autoComplete="name"
            aria-invalid={!!error}
            aria-describedby={error ? `${id}-error` : undefined}
            onChange={(event) => {
              setValue(event.target.value);
              setError("");
            }}
          />
          {error && <FieldError id={`${id}-error`}>{error}</FieldError>}
        </Field>
      </FieldDialog>
    </>
  );
}
