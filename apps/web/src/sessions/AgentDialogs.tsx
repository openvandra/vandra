import { type FormEvent, useState } from "react";
import { FieldDialog } from "@/components/field-dialog";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { focusOnOpen, useDialogFocus } from "../shared/focusOnOpen.ts";
import { t } from "../shared/messages.ts";
import { argLines } from "./machineAgents.ts";

// CustomAgentDialog adds a program as an agent: one speaking the agent
// plugin protocol, or with acp the Agent Client Protocol.
export function CustomAgentDialog({
  acp,
  onClose,
  onAdd,
}: {
  acp: boolean;
  onClose: () => void;
  onAdd: (agent: { name: string; executable: string; args: string[] }) => void;
}) {
  const [name, setName] = useState("");
  const [executable, setExecutable] = useState("");
  const [args, setArgs] = useState("");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim() || !executable.trim()) return;
    onAdd({ name: name.trim(), executable: executable.trim(), args: argLines(args) });
  };
  const dialogFocus = useDialogFocus();
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent {...dialogFocus} closeLabel={t("markdown.close")}>
        <form onSubmit={submit} className="grid gap-4">
          <DialogHeader>
            <DialogTitle>{acp ? t("agents.acpTitle") : t("agents.programTitle")}</DialogTitle>
          </DialogHeader>
          <DialogBody>
            <FieldGroup>
              <Field>
                <FieldLabel htmlFor="agent-name">{t("agents.name")}</FieldLabel>
                <Input
                  id="agent-name"
                  value={name}
                  maxLength={200}
                  autoFocus={focusOnOpen()}
                  onChange={(e) => setName(e.target.value)}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="agent-command">{t("agents.command")}</FieldLabel>
                <Input
                  id="agent-command"
                  className="font-mono"
                  value={executable}
                  maxLength={1024}
                  spellCheck={false}
                  onChange={(e) => setExecutable(e.target.value)}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="agent-args">{t("agents.args")}</FieldLabel>
                <Textarea
                  id="agent-args"
                  className="font-mono"
                  rows={3}
                  value={args}
                  spellCheck={false}
                  onChange={(e) => setArgs(e.target.value)}
                />
              </Field>
            </FieldGroup>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t("dialog.cancel")}
            </Button>
            <Button type="submit" disabled={!name.trim() || !executable.trim()}>
              {t("agents.addButton")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

// ProgramPathDialog chooses the program an agent runs, by its path.
export function ProgramPathDialog({
  initial,
  onClose,
  onChoose,
}: {
  initial: string;
  onClose: () => void;
  onChoose: (path: string) => void;
}) {
  const [path, setPath] = useState(initial);
  return (
    <FieldDialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={t("agents.program")}
      onSave={() => onChoose(path.trim())}
      canSave={!!path.trim()}
      labels={{ save: t("agents.choose"), cancel: t("dialog.cancel") }}
    >
      <Field>
        <FieldLabel htmlFor="agent-path">{t("agents.path")}</FieldLabel>
        <Input
          id="agent-path"
          className="font-mono"
          value={path}
          maxLength={1024}
          spellCheck={false}
          onChange={(e) => setPath(e.target.value)}
        />
      </Field>
    </FieldDialog>
  );
}
