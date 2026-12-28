import { PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { saveMcpServer } from "@vandra/app";
import { type FormEvent, useState } from "react";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import type { MessageKey } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import {
  buildSaveInit,
  type KnownAgent,
  type McpServerForm,
  newSecretRow,
  parseMcpServersJson,
  type SecretRow,
  type TransportChoice,
} from "./mcpServers.ts";

const transports: TransportChoice[] = ["http", "sse", "stdio"];

const transportKeys: Record<TransportChoice, MessageKey> = {
  http: "mcpServers.transport.http",
  sse: "mcpServers.transport.sse",
  stdio: "mcpServers.transport.stdio",
};

export function McpServerDialog({
  client,
  initial,
  agents,
  onClose,
}: {
  client: Remote;
  initial: McpServerForm;
  agents: KnownAgent[];
  onClose: () => void;
}) {
  const t = useMessages();
  const [form, setForm] = useState<McpServerForm>(initial);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const isEdit = Boolean(initial.id);

  const edit = (change: Partial<McpServerForm>) => {
    setForm((prev) => ({ ...prev, ...change }));
    setError("");
  };

  const toggleAgent = (id: string, checked: boolean) => {
    const next = checked ? [...new Set([...form.agents, id])] : form.agents.filter((a) => a !== id);
    edit({ agents: next });
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const built = buildSaveInit(form);
    if (!built.ok) {
      const reasons: Record<typeof built.reason, MessageKey> = {
        name: "mcpServers.invalidName",
        command: "mcpServers.invalidCommand",
        url: "mcpServers.invalidUrl",
        secretKey: "mcpServers.invalidSecretKey",
        timeout: "mcpServers.invalidTimeout",
      };
      setError(t(reasons[built.reason]));
      return;
    }
    setBusy(true);
    setError("");
    try {
      await saveMcpServer(client, built.init);
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.saveFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{isEdit ? t("mcpServers.editTitle") : t("mcpServers.addTitle")}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit}>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="mcp-name">{t("mcpServers.name")}</FieldLabel>
              <Input
                id="mcp-name"
                value={form.name}
                placeholder="github"
                onChange={(e) => edit({ name: e.target.value })}
              />
              <FieldDescription>{t("mcpServers.nameHint")}</FieldDescription>
            </Field>
            <Field>
              <FieldLabel>{t("mcpServers.transport")}</FieldLabel>
              <ToggleGroup
                size="sm"
                variant="outline"
                spacing={0}
                value={[form.transport]}
                onValueChange={(v: string[]) => {
                  if (v[0]) edit({ transport: v[0] as TransportChoice });
                }}
              >
                {transports.map((tr) => (
                  <ToggleGroupItem key={tr} value={tr}>
                    {t(transportKeys[tr])}
                  </ToggleGroupItem>
                ))}
              </ToggleGroup>
            </Field>
            {form.transport === "stdio" ? (
              <>
                <Field>
                  <FieldLabel htmlFor="mcp-command">{t("mcpServers.command")}</FieldLabel>
                  <Input
                    id="mcp-command"
                    value={form.command}
                    placeholder="npx"
                    onChange={(e) => edit({ command: e.target.value })}
                  />
                </Field>
                <Field>
                  <FieldLabel htmlFor="mcp-args">{t("mcpServers.args")}</FieldLabel>
                  <Textarea
                    id="mcp-args"
                    rows={3}
                    value={form.argsText}
                    placeholder="-y&#10;@modelcontextprotocol/server-filesystem&#10;/path"
                    onChange={(e) => edit({ argsText: e.target.value })}
                  />
                  <FieldDescription>{t("mcpServers.argsHint")}</FieldDescription>
                </Field>
                <SecretRowsField
                  label={t("mcpServers.env")}
                  addLabel={t("mcpServers.addEnv")}
                  keyPlaceholder="API_TOKEN"
                  rows={form.envRows}
                  onChange={(envRows) => edit({ envRows })}
                />
              </>
            ) : (
              <>
                <Field>
                  <FieldLabel htmlFor="mcp-url">{t("mcpServers.url")}</FieldLabel>
                  <Input
                    id="mcp-url"
                    value={form.url}
                    placeholder="https://example.com/mcp"
                    onChange={(e) => edit({ url: e.target.value })}
                  />
                </Field>
                <SecretRowsField
                  label={t("mcpServers.headers")}
                  addLabel={t("mcpServers.addHeader")}
                  keyPlaceholder="Authorization"
                  rows={form.headerRows}
                  onChange={(headerRows) => edit({ headerRows })}
                />
              </>
            )}
            {agents.length > 0 && (
              <Field>
                <FieldLabel>{t("mcpServers.agents")}</FieldLabel>
                <FieldDescription>{t("mcpServers.agentsHint")}</FieldDescription>
                <div className="flex flex-wrap gap-3 pt-1">
                  {agents.map((a) => {
                    const checked = form.agents.includes(a.id);
                    const id = `mcp-agent-${a.id}`;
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
              <FieldLabel htmlFor="mcp-note">{t("mcpServers.note")}</FieldLabel>
              <Input
                id="mcp-note"
                value={form.note}
                onChange={(e) => edit({ note: e.target.value })}
              />
            </Field>
            <div className="grid grid-cols-3 gap-2">
              <Field>
                <FieldLabel htmlFor="mcp-startup-timeout">
                  {t("mcpServers.startupTimeout")}
                </FieldLabel>
                <Input
                  id="mcp-startup-timeout"
                  inputMode="numeric"
                  placeholder="30"
                  value={form.startupTimeoutSec}
                  onChange={(e) => edit({ startupTimeoutSec: e.target.value })}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="mcp-call-timeout">{t("mcpServers.callTimeout")}</FieldLabel>
                <Input
                  id="mcp-call-timeout"
                  inputMode="numeric"
                  placeholder="60"
                  value={form.callTimeoutSec}
                  onChange={(e) => edit({ callTimeoutSec: e.target.value })}
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="mcp-idle-timeout">{t("mcpServers.idleTimeout")}</FieldLabel>
                <Input
                  id="mcp-idle-timeout"
                  inputMode="numeric"
                  placeholder="300"
                  value={form.idleTimeoutSec}
                  onChange={(e) => edit({ idleTimeoutSec: e.target.value })}
                />
              </Field>
            </div>
            <Field orientation="responsive">
              <FieldLabel htmlFor="mcp-enabled">{t("mcpServers.enabled")}</FieldLabel>
              <div className="flex">
                <Switch
                  id="mcp-enabled"
                  checked={form.enabled}
                  onCheckedChange={(enabled) => edit({ enabled })}
                />
              </div>
            </Field>
            <Field orientation="responsive">
              <FieldLabel htmlFor="mcp-local">{t("mcpServers.localOnly")}</FieldLabel>
              <div className="flex">
                <Switch
                  id="mcp-local"
                  checked={form.local}
                  onCheckedChange={(local) => edit({ local })}
                />
              </div>
              <FieldDescription>{t("mcpServers.localOnlyHint")}</FieldDescription>
            </Field>
            <Field orientation="responsive">
              <FieldLabel htmlFor="mcp-direct">{t("mcpServers.direct")}</FieldLabel>
              <div className="flex">
                <Switch
                  id="mcp-direct"
                  checked={form.direct}
                  onCheckedChange={(direct) => edit({ direct })}
                />
              </div>
              <FieldDescription>{t("mcpServers.directHint")}</FieldDescription>
            </Field>
            {form.transport === "stdio" && (
              <Field orientation="responsive">
                <FieldLabel htmlFor="mcp-keep-alive">{t("mcpServers.keepAlive")}</FieldLabel>
                <div className="flex">
                  <Switch
                    id="mcp-keep-alive"
                    checked={form.keepAlive}
                    onCheckedChange={(keepAlive) => edit({ keepAlive })}
                  />
                </div>
                <FieldDescription>{t("mcpServers.keepAliveHint")}</FieldDescription>
              </Field>
            )}
            {error && <PrivateError>{error}</PrivateError>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={onClose}>
                {t("mcpServers.cancel")}
              </Button>
              <Button type="submit" size="sm" disabled={busy}>
                {t("mcpServers.save")}
              </Button>
            </div>
          </FieldGroup>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function McpImportJsonDialog({ client, onClose }: { client: Remote; onClose: () => void }) {
  const t = useMessages();
  const [raw, setRaw] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    const parsed = parseMcpServersJson(raw);
    if (!parsed.ok) {
      const reasons: Record<typeof parsed.reason, MessageKey> = {
        json: "mcpServers.importInvalidJson",
        empty: "mcpServers.importEmpty",
        entry: "mcpServers.importInvalidEntry",
      };
      setError(t(reasons[parsed.reason]));
      return;
    }
    setBusy(true);
    setError("");
    try {
      for (const init of parsed.servers) {
        await saveMcpServer(client, init);
      }
      onClose();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("mcpServers.saveFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t("mcpServers.importTitle")}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit}>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="mcp-import-json">{t("mcpServers.importLabel")}</FieldLabel>
              <Textarea
                id="mcp-import-json"
                rows={8}
                value={raw}
                placeholder={
                  '{\n  "mcpServers": {\n    "github": {\n      "url": "https://api.githubcopilot.com/mcp/"\n    }\n  }\n}'
                }
                onChange={(e) => {
                  setRaw(e.target.value);
                  setError("");
                }}
              />
              <FieldDescription>{t("mcpServers.importHint")}</FieldDescription>
            </Field>
            {error && <PrivateError>{error}</PrivateError>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={onClose}>
                {t("mcpServers.cancel")}
              </Button>
              <Button type="submit" size="sm" disabled={busy}>
                {t("mcpServers.importAction")}
              </Button>
            </div>
          </FieldGroup>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function SecretRowsField({
  label,
  addLabel,
  keyPlaceholder,
  rows,
  onChange,
}: {
  label: string;
  addLabel: string;
  keyPlaceholder: string;
  rows: SecretRow[];
  onChange: (rows: SecretRow[]) => void;
}) {
  const t = useMessages();
  const update = (id: string, patch: Partial<SecretRow>) => {
    onChange(rows.map((r) => (r.id === id ? { ...r, ...patch } : r)));
  };
  const remove = (id: string) => {
    onChange(rows.filter((r) => r.id !== id));
  };
  const add = () => {
    onChange([...rows, newSecretRow()]);
  };

  return (
    <Field>
      <FieldLabel>{label}</FieldLabel>
      <div className="flex flex-col gap-2">
        {rows.map((row) => (
          <div key={row.id} className="flex items-center gap-2">
            <Input
              aria-label={keyPlaceholder}
              placeholder={keyPlaceholder}
              value={row.key}
              disabled={row.kept}
              onChange={(e) => update(row.id, { key: e.target.value })}
            />
            <Input
              type="password"
              aria-label={t("mcpServers.secretValue")}
              placeholder={
                row.kept
                  ? row.hint
                    ? t("mcpServers.secretSavedHint", { hint: row.hint })
                    : t("mcpServers.secretSaved")
                  : t("mcpServers.secretValue")
              }
              value={row.value}
              onChange={(e) => update(row.id, { value: e.target.value })}
            />
            <Button type="button" variant="ghost" size="sm" onClick={() => remove(row.id)}>
              {t("mcpServers.removeRow")}
            </Button>
          </div>
        ))}
        <div className="flex">
          <Button type="button" variant="outline" size="sm" onClick={add}>
            <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} aria-hidden />
            {addLabel}
          </Button>
        </div>
      </div>
    </Field>
  );
}
