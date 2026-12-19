import type { Remote } from "@bowl42/keywire/state";
import { ArrowDown01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  type Agent,
  type ChildDefaults,
  type Provider,
  setProjectChildDefaults,
} from "@vandra/app";
import { useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Button } from "@/components/ui/button";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { ChildDefaultsRows } from "./ChildDefaultsRows.tsx";
import { factOf, formOf, initOf } from "./childDefaults.ts";

// ProjectChildDefaults says what sessions agents start in a project run
// on, and opens the project's override of the Network's setting, kept on
// client's Node.
export function ProjectChildDefaults({
  client,
  path,
  held,
  network,
  agents,
  providers,
}: {
  client: Remote;
  path: string;
  held: ChildDefaults | undefined;
  network: ChildDefaults | undefined;
  agents: Agent[];
  providers: Provider[];
}) {
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState(() => formOf(held));
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const base = formOf(network);
  const fact = factOf(formOf(held), base, agents, providers);
  const shown = [
    ...(fact.network ? [t("childDefaults.network")] : []),
    fact.agent || t("childDefaults.sameAgent"),
    ...(fact.agent ? [fact.model || t("childDefaults.auto")] : []),
    ...(fact.effort ? [fact.effort] : []),
    ...(fact.custom > 0 ? [t("childDefaults.custom", { n: fact.custom })] : []),
  ].join(" · ");
  const save = async () => {
    setPending(true);
    setError("");
    const out = await setProjectChildDefaults(client, path, initOf(form));
    setPending(false);
    if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
    setOpen(false);
  };
  return (
    <>
      <Button
        variant="ghost"
        size="xs"
        className="-mx-2"
        title={shown}
        onClick={() => {
          setForm(formOf(held));
          setError("");
          setOpen(true);
        }}
      >
        <span className="truncate">{shown}</span>
        <HugeiconsIcon icon={ArrowDown01Icon} strokeWidth={2} />
      </Button>
      <FieldDialog
        open={open}
        onOpenChange={setOpen}
        title={t("childDefaults.title")}
        onSave={() => void save()}
        pending={pending}
        labels={{ save: t("dialog.save"), cancel: t("dialog.cancel") }}
      >
        <ChildDefaultsRows
          form={form}
          onChange={setForm}
          agents={agents}
          providers={providers}
          network={base}
        />
        {error && <FieldError>{error}</FieldError>}
      </FieldDialog>
    </>
  );
}
