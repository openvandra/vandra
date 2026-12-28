import { PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  adoptSkill,
  type DiscoveredSkill,
  decodeProjectSkillOverrides,
  decodeSkill,
  decodeSkillSettings,
  deleteSkill,
  discoverSkills,
  PROJECT_SKILL_OVERRIDES,
  type ProjectSkillOverrides,
  SKILL_SETTINGS,
  SKILLS,
  type Skill,
  type SkillSettings,
  saveSkill,
  saveSkillSettings,
  setProjectSkillOverrides,
  syncGitSkill,
} from "@vandra/app";
import { useCallback, useEffect, useMemo, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { noRows, useCollection } from "../node/hooks.ts";
import type { NodeClient } from "../node/nodes.ts";
import { EmptyNote } from "../shared/EmptyNote.tsx";
import { useMasking } from "../shared/Masked.tsx";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import type { NodeModel } from "./nodeModels.ts";
import { SkillEditorDialog, SkillImportGitDialog } from "./SkillDialogs.tsx";
import { SkillRegistryDialog } from "./SkillRegistryDialog.tsx";
import {
  emptySkillForm,
  formFromSkill,
  type KnownSkillAgent,
  knownSkillAgents,
  type ManagedSkill,
  mergeManagedSkills,
  type SkillForm,
  skillClientFor,
  toggleSkillEnabledInit,
} from "./skills.ts";

type OverrideState = "default" | "enable" | "disable";

// SkillsSettings manages Vandra's Skill Hub: Network-synced or local skills,
// manifest-tracked syncing into agent directories, Git imports, host discovery,
// and per-project overrides.
export function SkillsSettings({
  nodes,
  models,
}: {
  nodes: NodeClient[];
  models: Map<string, NodeModel>;
}) {
  const t = useMessages();
  const [held, setHeld] = useState<Record<string, Skill[] | undefined>>({});
  const hold = useCallback(
    (key: string, skills: Skill[] | undefined) => setHeld((h) => ({ ...h, [key]: skills })),
    [],
  );
  const managedSkills = mergeManagedSkills(
    nodes.map((n) => ({ key: n.entry.key, skills: held[n.entry.key] ?? [] })),
  );
  const skills = managedSkills.map((m) => m.skill);
  const loaded = nodes.some((n) => held[n.entry.key] !== undefined);
  const target = nodes.find((n) => n.entry.state === "connected") ?? nodes[0];
  const targetModel = target ? models.get(target.entry.key) : undefined;
  const targetSkills = managedSkills
    .filter((m) => !m.skill.local || m.ownerKey === target?.entry.key)
    .map((m) => m.skill);
  const agents = knownSkillAgents(models.values());

  const [editing, setEditing] = useState<{ form: SkillForm; client: Remote } | null>(null);
  const [importingGit, setImportingGit] = useState(false);
  const [browsingRegistry, setBrowsingRegistry] = useState(false);
  const [busyKey, setBusyKey] = useState("");
  const [syncingKey, setSyncingKey] = useState("");
  const [error, setError] = useState("");

  const clientFor = (entry: ManagedSkill): Remote | undefined =>
    skillClientFor(
      entry,
      nodes.map((n) => ({ key: n.entry.key, client: n.client })),
      target?.client,
    );

  const toggle = async (entry: ManagedSkill, enabled: boolean) => {
    const client = clientFor(entry);
    if (!client || busyKey) return;
    setBusyKey(entry.key);
    setError("");
    try {
      await saveSkill(client, toggleSkillEnabledInit(entry.skill, enabled));
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.saveFailed"));
    } finally {
      setBusyKey("");
    }
  };

  const remove = async (entry: ManagedSkill) => {
    const client = clientFor(entry);
    if (!client || busyKey) return;
    setBusyKey(entry.key);
    setError("");
    try {
      await deleteSkill(client, entry.skill.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.deleteFailed"));
    } finally {
      setBusyKey("");
    }
  };

  const syncUpstream = async (entry: ManagedSkill) => {
    const client = clientFor(entry);
    if (!client || syncingKey) return;
    setSyncingKey(entry.key);
    setError("");
    try {
      await syncGitSkill(client, entry.skill.id);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.syncFailed"));
    } finally {
      setSyncingKey("");
    }
  };

  const openEditor = (entry: ManagedSkill) => {
    const client = clientFor(entry);
    if (!client) return;
    setEditing({ form: formFromSkill(entry.skill), client });
  };

  return (
    <>
      {nodes.map((n) => (
        <HeldSkills key={n.entry.key} id={n.entry.key} client={n.client} onHeld={hold} />
      ))}
      <div className="flex flex-col gap-6">
        {target && <SkillSyncSettingsSection client={target.client} />}
        <AgentAppProjectSection title={t("skills.managedSection")}>
          <div className="flex flex-col gap-4">
            <p className="text-muted-foreground text-sm">{t("skills.description")}</p>
            <ItemGroup>
              {loaded && !managedSkills.length && <EmptyNote label={t("skills.empty")} />}
              {managedSkills.map((entry) => (
                <SkillRow
                  key={entry.key}
                  skill={entry.skill}
                  agents={agents}
                  busy={busyKey === entry.key}
                  syncing={syncingKey === entry.key}
                  onToggle={(enabled) => void toggle(entry, enabled)}
                  onSync={() => void syncUpstream(entry)}
                  onEdit={() => openEditor(entry)}
                  onDelete={() => void remove(entry)}
                />
              ))}
            </ItemGroup>
            {target && (
              <div className="flex flex-wrap gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setEditing({ form: emptySkillForm(), client: target.client })}
                >
                  <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} aria-hidden />
                  {t("skills.add")}
                </Button>
                <Button variant="outline" size="sm" onClick={() => setBrowsingRegistry(true)}>
                  {t("skills.browseRegistry")}
                </Button>
                <Button variant="outline" size="sm" onClick={() => setImportingGit(true)}>
                  {t("skills.importGit")}
                </Button>
              </div>
            )}
            {error && <PrivateError>{error}</PrivateError>}
          </div>
        </AgentAppProjectSection>
        {target && <DiscoveredSkillsSection client={target.client} />}
        {target && targetModel && targetModel.projects.length > 0 && targetSkills.length > 0 && (
          <ProjectSkillOverridesSection
            client={target.client}
            projects={targetModel.projects.map((p) => p.path)}
            skills={targetSkills}
          />
        )}
      </div>
      {editing && (
        <SkillEditorDialog
          client={editing.client}
          initial={editing.form}
          agents={agents}
          onClose={() => setEditing(null)}
        />
      )}
      {target && importingGit && (
        <SkillImportGitDialog
          client={target.client}
          agents={agents}
          onClose={() => setImportingGit(false)}
        />
      )}
      {target && browsingRegistry && (
        <SkillRegistryDialog
          client={target.client}
          skills={skills}
          agents={agents}
          onClose={() => setBrowsingRegistry(false)}
        />
      )}
    </>
  );
}

function SkillSyncSettingsSection({ client }: { client: Remote }) {
  const t = useMessages();
  const rows = useCollection(client, SKILL_SETTINGS);
  const settings: SkillSettings | undefined = useMemo(() => {
    const first = (rows ?? noRows)[0];
    return first ? decodeSkillSettings(first.data) : undefined;
  }, [rows]);
  const syncEnabled = settings?.syncToAgents ?? true;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const toggleSync = async (checked: boolean) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await saveSkillSettings(client, { syncToAgents: checked });
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.saveFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AgentAppProjectSection title={t("skills.syncSection")}>
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel htmlFor="skills-sync-agents">{t("skills.syncToAgents")}</FieldLabel>
          <div className="flex">
            <Switch
              id="skills-sync-agents"
              checked={syncEnabled}
              disabled={busy}
              onCheckedChange={(v) => void toggleSync(v)}
            />
          </div>
          <FieldDescription>{t("skills.syncToAgentsHint")}</FieldDescription>
        </Field>
        {error && <PrivateError>{error}</PrivateError>}
      </FieldGroup>
    </AgentAppProjectSection>
  );
}

function DiscoveredSkillsSection({ client }: { client: Remote }) {
  const t = useMessages();
  const masked = useMasking();
  const [items, setItems] = useState<DiscoveredSkill[] | null>(null);
  const [scanning, setScanning] = useState(false);
  const [adoptingPath, setAdoptingPath] = useState("");
  const [error, setError] = useState("");

  const scan = useCallback(async () => {
    setScanning(true);
    setError("");
    try {
      const found = await discoverSkills(client);
      setItems(found);
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.discoverFailed"));
    } finally {
      setScanning(false);
    }
  }, [client, t]);

  useEffect(() => {
    void scan();
  }, [scan]);

  const adopt = async (item: DiscoveredSkill) => {
    if (adoptingPath) return;
    setAdoptingPath(item.path);
    setError("");
    try {
      await adoptSkill(client, { path: item.path, local: false });
      await scan();
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.adoptFailed"));
    } finally {
      setAdoptingPath("");
    }
  };

  return (
    <AgentAppProjectSection title={t("skills.discoveredSection")}>
      <div className="flex flex-col gap-4">
        <div className="flex items-center justify-between gap-2">
          <p className="text-muted-foreground text-sm">{t("skills.discoveredHint")}</p>
          <Button variant="outline" size="sm" disabled={scanning} onClick={() => void scan()}>
            {scanning ? t("skills.scanning") : t("skills.scan")}
          </Button>
        </div>
        {items && (
          <ItemGroup>
            {items.length === 0 && <EmptyNote label={t("skills.discoveredEmpty")} />}
            {items.map((item) => (
              <Item key={`${item.agent}:${item.path}`} size="compact" role="listitem">
                <ItemContent className="min-w-0">
                  <ItemTitle>
                    <span className="truncate">{masked ? "***" : item.name}</span>
                    <Badge variant="outline">{item.agent}</Badge>
                    {item.managed && <Badge variant="secondary">{t("skills.managedBadge")}</Badge>}
                  </ItemTitle>
                  <ItemDescription className="truncate">
                    {item.description ? `${item.description} · ` : ""}
                    {masked ? "***" : item.path}
                  </ItemDescription>
                </ItemContent>
                {!item.managed && (
                  <ItemActions>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={adoptingPath === item.path}
                      onClick={() => void adopt(item)}
                    >
                      {t("skills.adopt")}
                    </Button>
                  </ItemActions>
                )}
              </Item>
            ))}
          </ItemGroup>
        )}
        {error && <PrivateError>{error}</PrivateError>}
      </div>
    </AgentAppProjectSection>
  );
}

function ProjectSkillOverridesSection({
  client,
  projects,
  skills,
}: {
  client: Remote;
  projects: string[];
  skills: Skill[];
}) {
  const t = useMessages();
  const masked = useMasking();
  const rows = useCollection(client, PROJECT_SKILL_OVERRIDES);
  const byProject = useMemo(() => {
    const map = new Map<string, ProjectSkillOverrides>();
    for (const r of rows ?? noRows) {
      map.set(r.id, decodeProjectSkillOverrides(r.data));
    }
    return map;
  }, [rows]);

  const [selected, setSelected] = useState(projects[0] ?? "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const activeProject = projects.includes(selected) ? selected : (projects[0] ?? "");
  const current = byProject.get(activeProject);
  const enabledSet = useMemo(() => new Set(current?.enableSkills ?? []), [current]);
  const disabledSet = useMemo(() => new Set(current?.disableSkills ?? []), [current]);

  const choices = useMemo(
    () =>
      projects.map((p) => ({
        value: p,
        label: masked ? "***" : p,
      })),
    [projects, masked],
  );

  const setOverride = async (skillId: string, next: OverrideState) => {
    if (!activeProject || busy) return;
    const en = new Set(enabledSet);
    const dis = new Set(disabledSet);
    en.delete(skillId);
    dis.delete(skillId);
    if (next === "enable") en.add(skillId);
    if (next === "disable") dis.add(skillId);
    setBusy(true);
    setError("");
    try {
      await setProjectSkillOverrides(client, activeProject, {
        enableSkills: [...en].sort(),
        disableSkills: [...dis].sort(),
      });
    } catch (e) {
      setError(e instanceof Error ? e.message : t("skills.saveFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <AgentAppProjectSection title={t("skills.projectOverridesSection")}>
      <div className="flex flex-col gap-4">
        <p className="text-muted-foreground text-sm">{t("skills.projectOverridesHint")}</p>
        <Field>
          <FieldLabel>{t("skills.projectSelect")}</FieldLabel>
          <Select
            items={choices}
            value={activeProject}
            onValueChange={(v) => {
              if (v !== null) setSelected(v);
            }}
          >
            <SelectTrigger className="w-full" aria-label={t("skills.projectSelect")}>
              <SelectValue>{masked ? "***" : activeProject}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              {choices.map((c) => (
                <SelectItem key={c.value} value={c.value}>
                  {c.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <ItemGroup>
          {skills.map((skill) => {
            const state: OverrideState = enabledSet.has(skill.id)
              ? "enable"
              : disabledSet.has(skill.id)
                ? "disable"
                : "default";
            return (
              <Item key={skill.id} size="compact" role="listitem">
                <ItemContent className="min-w-0">
                  <ItemTitle className="truncate">{masked ? "***" : skill.name}</ItemTitle>
                </ItemContent>
                <ItemActions>
                  <ToggleGroup
                    size="sm"
                    variant="outline"
                    spacing={0}
                    value={[state]}
                    onValueChange={(v: string[]) => {
                      if (v[0]) void setOverride(skill.id, v[0] as OverrideState);
                    }}
                  >
                    <ToggleGroupItem value="default" disabled={busy}>
                      {t("skills.overrideDefault")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="enable" disabled={busy}>
                      {t("skills.overrideEnable")}
                    </ToggleGroupItem>
                    <ToggleGroupItem value="disable" disabled={busy}>
                      {t("skills.overrideDisable")}
                    </ToggleGroupItem>
                  </ToggleGroup>
                </ItemActions>
              </Item>
            );
          })}
        </ItemGroup>
        {error && <PrivateError>{error}</PrivateError>}
      </div>
    </AgentAppProjectSection>
  );
}

function HeldSkills({
  id,
  client,
  onHeld,
}: {
  id: string;
  client: Remote;
  onHeld: (id: string, skills: Skill[] | undefined) => void;
}) {
  const rows = useCollection(client, SKILLS);
  useEffect(() => {
    onHeld(id, rows === undefined ? undefined : (rows ?? noRows).map((r) => decodeSkill(r.data)));
  }, [id, rows, onHeld]);
  useEffect(() => () => onHeld(id, undefined), [id, onHeld]);
  return null;
}

function SkillRow({
  skill,
  agents,
  busy,
  syncing,
  onToggle,
  onSync,
  onEdit,
  onDelete,
}: {
  skill: Skill;
  agents: KnownSkillAgent[];
  busy: boolean;
  syncing: boolean;
  onToggle: (enabled: boolean) => void;
  onSync: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const t = useMessages();
  const masked = useMasking();
  const isGit = skill.source?.kind === "git" && Boolean(skill.source.repo);
  const agentNames =
    skill.agents.length === 0
      ? t("skills.allAgents")
      : skill.agents.map((id) => agents.find((a) => a.id === id)?.name ?? id).join(", ");

  return (
    <Item size="compact" role="listitem">
      <ItemContent className="min-w-0">
        <ItemTitle>
          <span className="truncate">{masked ? "***" : skill.name}</span>
          {isGit && <Badge variant="outline">{t("skills.gitBadge")}</Badge>}
          {skill.local && <Badge variant="secondary">{t("skills.localBadge")}</Badge>}
          {!skill.enabled && <Badge variant="secondary">{t("skills.disabled")}</Badge>}
          {skill.files.length > 0 && (
            <Badge variant="outline">{t("skills.filesCount", { count: skill.files.length })}</Badge>
          )}
        </ItemTitle>
        <ItemDescription className="truncate">
          {skill.description ? `${masked ? "***" : skill.description} · ` : ""}
          {agentNames}
          {isGit && skill.source?.repo && ` · ${masked ? "***" : skill.source.repo}`}
          {isGit && skill.source?.commit && ` @ ${skill.source.commit.slice(0, 7)}`}
          {skill.note && ` · ${masked ? "***" : skill.note}`}
        </ItemDescription>
      </ItemContent>
      <ItemActions>
        <Switch
          aria-label={t("skills.enabled")}
          checked={skill.enabled}
          disabled={busy}
          onCheckedChange={onToggle}
        />
        {isGit && (
          <Button variant="ghost" size="sm" disabled={syncing || busy} onClick={onSync}>
            {syncing ? t("skills.syncing") : t("skills.sync")}
          </Button>
        )}
        <Button variant="ghost" size="sm" disabled={busy} onClick={onEdit}>
          {t("skills.edit")}
        </Button>
        <Button variant="ghost" size="sm" disabled={busy} onClick={onDelete}>
          {t("skills.delete")}
        </Button>
      </ItemActions>
    </Item>
  );
}
