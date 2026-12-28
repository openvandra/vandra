import { PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { importGitSkills, saveSkill } from "@vandra/app";
import { type FormEvent, useState } from "react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import type { MessageKey } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import {
  buildSaveSkillInit,
  type KnownSkillAgent,
  newSkillFileRow,
  parseSkillNamesList,
  type SkillFileRow,
  type SkillForm,
  validGitRepoInput,
} from "./skills.ts";

export function SkillEditorDialog({
  client,
  initial,
  agents,
  onClose,
}: {
  client: Remote;
  initial: SkillForm;
  agents: KnownSkillAgent[];
  onClose: () => void;
}) {
  const t = useMessages();
  const [form, setForm] = useState<SkillForm>(initial);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const isEdit = Boolean(initial.id);

  const edit = (change: Partial<SkillForm>) => {
    setForm((prev) => ({ ...prev, ...change }));
    setError("");
  };

  const toggleAgent = (id: string, checked: boolean) => {
    const next = checked ? [...new Set([...form.agents, id])] : form.agents.filter((a) => a !== id);
    edit({ agents: next });
  };

  const updateFile = (id: string, patch: Partial<SkillFileRow>) => {
    edit({ files: form.files.map((f) => (f.id === id ? { ...f, ...patch } : f)) });
  };

  const removeFile = (id: string) => {
    edit({ files: form.files.filter((f) => f.id !== id) });
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const built = buildSaveSkillInit(form);
    if (!built.ok) {
      const reasons: Record<typeof built.reason, MessageKey> = {
        name: "skills.invalidName",
        content: "skills.invalidContent",
        filePath: "skills.invalidFilePath",
      };
      setError(t(reasons[built.reason]));
      return;
    }
    setBusy(true);
    setError("");
    try {
      await saveSkill(client, built.init);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.saveFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{isEdit ? t("skills.editTitle") : t("skills.addTitle")}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit}>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="skill-name">{t("skills.name")}</FieldLabel>
              <Input
                id="skill-name"
                value={form.name}
                placeholder="code-review"
                onChange={(e) => edit({ name: e.target.value })}
              />
              <FieldDescription>{t("skills.nameHint")}</FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="skill-description">{t("skills.fieldDescription")}</FieldLabel>
              <Input
                id="skill-description"
                value={form.description}
                placeholder={t("skills.descriptionPlaceholder")}
                onChange={(e) => edit({ description: e.target.value })}
              />
            </Field>
            <Field>
              <FieldLabel htmlFor="skill-content">{t("skills.content")}</FieldLabel>
              <Textarea
                id="skill-content"
                rows={10}
                className="font-mono text-xs"
                value={form.content}
                onChange={(e) => edit({ content: e.target.value })}
              />
              <FieldDescription>{t("skills.contentHint")}</FieldDescription>
            </Field>
            <Field>
              <FieldLabel>{t("skills.bundledFiles")}</FieldLabel>
              <div className="flex flex-col gap-2">
                {form.files.map((file) => (
                  <div key={file.id} className="flex flex-col gap-2 rounded-md border p-2">
                    <div className="flex items-center gap-2">
                      <Input
                        aria-label={t("skills.filePath")}
                        placeholder="scripts/check.sh"
                        value={file.path}
                        onChange={(e) => updateFile(file.id, { path: e.target.value })}
                      />
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => removeFile(file.id)}
                      >
                        {t("skills.removeFile")}
                      </Button>
                    </div>
                    <Textarea
                      rows={4}
                      className="font-mono text-xs"
                      aria-label={t("skills.fileContent")}
                      value={file.content}
                      onChange={(e) => updateFile(file.id, { content: e.target.value })}
                    />
                  </div>
                ))}
                <div className="flex">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => edit({ files: [...form.files, newSkillFileRow()] })}
                  >
                    <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} aria-hidden />
                    {t("skills.addFile")}
                  </Button>
                </div>
              </div>
            </Field>
            {agents.length > 0 && (
              <Field>
                <FieldLabel>{t("skills.agents")}</FieldLabel>
                <FieldDescription>{t("skills.agentsHint")}</FieldDescription>
                <div className="flex flex-wrap gap-3 pt-1">
                  {agents.map((a) => {
                    const checked = form.agents.includes(a.id);
                    const id = `skill-agent-${a.id}`;
                    return (
                      <label key={a.id} htmlFor={id} className="flex items-center gap-2 text-sm">
                        <Checkbox
                          id={id}
                          checked={checked}
                          onCheckedChange={(v) => toggleAgent(a.id, v === true)}
                        />
                        <span>{a.name}</span>
                      </label>
                    );
                  })}
                </div>
              </Field>
            )}
            <Field>
              <FieldLabel htmlFor="skill-note">{t("skills.note")}</FieldLabel>
              <Input
                id="skill-note"
                value={form.note}
                onChange={(e) => edit({ note: e.target.value })}
              />
            </Field>
            <Field orientation="responsive">
              <FieldLabel htmlFor="skill-enabled">{t("skills.enabled")}</FieldLabel>
              <div className="flex">
                <Switch
                  id="skill-enabled"
                  checked={form.enabled}
                  onCheckedChange={(enabled) => edit({ enabled })}
                />
              </div>
            </Field>
            <Field orientation="responsive">
              <FieldLabel htmlFor="skill-local">{t("skills.localOnly")}</FieldLabel>
              <div className="flex">
                <Switch
                  id="skill-local"
                  checked={form.local}
                  onCheckedChange={(local) => edit({ local })}
                />
              </div>
              <FieldDescription>{t("skills.localOnlyHint")}</FieldDescription>
            </Field>
            {error && <PrivateError>{error}</PrivateError>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={onClose}>
                {t("skills.cancel")}
              </Button>
              <Button type="submit" size="sm" disabled={busy}>
                {t("skills.save")}
              </Button>
            </div>
          </FieldGroup>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function SkillImportGitDialog({
  client,
  agents,
  onClose,
}: {
  client: Remote;
  agents: KnownSkillAgent[];
  onClose: () => void;
}) {
  const t = useMessages();
  const [repo, setRepo] = useState("");
  const [ref, setRef] = useState("");
  const [subpath, setSubpath] = useState("");
  const [namesText, setNamesText] = useState("");
  const [selectedAgents, setSelectedAgents] = useState<string[]>([]);
  const [local, setLocal] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const toggleAgent = (id: string, checked: boolean) => {
    setSelectedAgents((prev) =>
      checked ? [...new Set([...prev, id])] : prev.filter((a) => a !== id),
    );
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!validGitRepoInput(repo)) {
      setError(t("skills.invalidGitRepo"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      await importGitSkills(client, {
        repo: repo.trim(),
        ref: ref.trim(),
        subpath: subpath.trim(),
        skillNames: parseSkillNamesList(namesText),
        local,
        agents: [...selectedAgents].sort(),
        enabled: true,
      });
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.importGitFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("skills.importGitTitle")}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit}>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="skill-git-repo">{t("skills.gitRepo")}</FieldLabel>
              <Input
                id="skill-git-repo"
                value={repo}
                placeholder="owner/repo or https://github.com/owner/repo"
                onChange={(e) => {
                  setRepo(e.target.value);
                  setError("");
                }}
              />
              <FieldDescription>{t("skills.gitRepoHint")}</FieldDescription>
            </Field>
            <div className="grid grid-cols-2 gap-2">
              <Field>
                <FieldLabel htmlFor="skill-git-ref">{t("skills.gitRef")}</FieldLabel>
                <Input
                  id="skill-git-ref"
                  value={ref}
                  placeholder="main"
                  onChange={(e) => setRef(e.target.value)}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="skill-git-subpath">{t("skills.gitSubpath")}</FieldLabel>
                <Input
                  id="skill-git-subpath"
                  value={subpath}
                  placeholder="skills/review"
                  onChange={(e) => setSubpath(e.target.value)}
                />
              </Field>
            </div>
            <Field>
              <FieldLabel htmlFor="skill-git-names">{t("skills.gitSkillNames")}</FieldLabel>
              <Input
                id="skill-git-names"
                value={namesText}
                placeholder="skill-a, skill-b"
                onChange={(e) => setNamesText(e.target.value)}
              />
              <FieldDescription>{t("skills.gitSkillNamesHint")}</FieldDescription>
            </Field>
            {agents.length > 0 && (
              <Field>
                <FieldLabel>{t("skills.agents")}</FieldLabel>
                <div className="flex flex-wrap gap-3 pt-1">
                  {agents.map((a) => {
                    const checked = selectedAgents.includes(a.id);
                    const id = `skill-git-agent-${a.id}`;
                    return (
                      <label key={a.id} htmlFor={id} className="flex items-center gap-2 text-sm">
                        <Checkbox
                          id={id}
                          checked={checked}
                          onCheckedChange={(v) => toggleAgent(a.id, v === true)}
                        />
                        <span>{a.name}</span>
                      </label>
                    );
                  })}
                </div>
              </Field>
            )}
            <Field orientation="responsive">
              <FieldLabel htmlFor="skill-git-local">{t("skills.localOnly")}</FieldLabel>
              <div className="flex">
                <Switch id="skill-git-local" checked={local} onCheckedChange={setLocal} />
              </div>
            </Field>
            {error && <PrivateError>{error}</PrivateError>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={onClose}>
                {t("skills.cancel")}
              </Button>
              <Button type="submit" size="sm" disabled={busy}>
                {busy ? t("skills.importing") : t("skills.importGitAction")}
              </Button>
            </div>
          </FieldGroup>
        </form>
      </DialogContent>
    </Dialog>
  );
}
