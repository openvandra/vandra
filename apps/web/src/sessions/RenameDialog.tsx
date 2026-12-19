import type { AppCommands, Session } from "@vandra/app";
import { useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { fitsTitle } from "./projects.ts";

// RenameDialog gives session another title.
export function RenameDialog({
  session,
  commands,
  onClose,
}: {
  session: Session | undefined;
  commands: AppCommands;
  onClose: () => void;
}) {
  const [title, setTitle] = useState("");
  const masked = useMasking();
  const [error, setError] = useState("");
  // Each opening starts from the title the session has then, kept while
  // the dialog closes; the session's updates meanwhile leave what is typed.
  const [shown, setShown] = useState<Session>();
  const [opened, setOpened] = useState(false);
  if (!!session !== opened) {
    setOpened(!!session);
    if (session) {
      setShown(session);
      setTitle(session.title);
      setError("");
    }
  }
  const clean = title.trim();
  const save = async () => {
    if (!shown) return;
    if (clean === shown.title) return onClose();
    const out = await commands.rename(shown.id, clean);
    if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
    onClose();
  };
  return (
    <FieldDialog
      open={!!session}
      onOpenChange={(open) => !open && onClose()}
      title={t("session.renameTitle")}
      onSave={() => void save()}
      canSave={fitsTitle(clean)}
      labels={{ save: t("dialog.save"), cancel: t("dialog.cancel") }}
    >
      <Field data-invalid={!!error}>
        <FieldLabel htmlFor="session-title">{t("session.renameLabel")}</FieldLabel>
        <Input
          type={masked ? "password" : "text"}
          id="session-title"
          value={title}
          autoComplete="off"
          onChange={(e) => setTitle(e.target.value)}
        />
        {error && <FieldError>{error}</FieldError>}
      </Field>
    </FieldDialog>
  );
}
