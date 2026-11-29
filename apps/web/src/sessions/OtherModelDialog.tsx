import { useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { t } from "../shared/messages.ts";

// modelId is how the Node takes a model's id.
export const modelId = /^[A-Za-z0-9._\-:/@[\]]{1,128}$/;

// OtherModelDialog takes the id of a model the agent does not list.
export function OtherModelDialog({
  open,
  onOpenChange,
  agent,
  value,
  onChoose,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  agent: string;
  value: string;
  onChoose: (id: string) => void;
}) {
  const [id, setId] = useState(value);
  // Each opening starts from the id given.
  const [opened, setOpened] = useState(open);
  if (open !== opened) {
    setOpened(open);
    if (open) setId(value);
  }
  const clean = id.trim();
  return (
    <FieldDialog
      open={open}
      onOpenChange={onOpenChange}
      title={t("model.otherTitle")}
      description={t("model.otherHint", { agent })}
      onSave={() => {
        onChoose(clean);
        onOpenChange(false);
      }}
      canSave={modelId.test(clean)}
      labels={{ save: t("model.otherUse"), cancel: t("dialog.cancel") }}
    >
      <Field>
        <FieldLabel htmlFor="other-model">{t("model.otherLabel")}</FieldLabel>
        <Input
          id="other-model"
          value={id}
          autoComplete="off"
          spellCheck={false}
          onChange={(e) => setId(e.target.value)}
        />
      </Field>
    </FieldDialog>
  );
}
