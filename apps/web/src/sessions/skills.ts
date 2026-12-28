import type { RegistrySkill, SaveSkillInit, Skill } from "@vandra/app";
import type { NodeModel } from "./nodeModels.ts";

export interface SkillFileRow {
  id: string;
  path: string;
  content: string;
}

let nextFileRowId = 1;
export function newSkillFileRow(path = "", content = ""): SkillFileRow {
  return { id: `file-${nextFileRowId++}`, path, content };
}

export interface SkillForm {
  id: string;
  name: string;
  description: string;
  content: string;
  files: SkillFileRow[];
  enabled: boolean;
  agents: string[];
  local: boolean;
  note: string;
}

export interface KnownSkillAgent {
  id: string;
  name: string;
}

const skillNamePattern = /^[a-z0-9][a-z0-9_-]{0,63}$/;

export function validSkillName(name: string): boolean {
  return skillNamePattern.test(name.trim());
}

export interface ManagedSkill {
  key: string;
  skill: Skill;
  // ownerKey identifies the owning Node for Node-local skills so toggle, edit,
  // sync, and delete target that Node instead of an arbitrary connected Node.
  ownerKey?: string;
}

export function mergeManagedSkills(
  byNode: readonly { key: string; skills: readonly Skill[] }[],
): ManagedSkill[] {
  const shared = new Map<string, ManagedSkill>();
  const local: ManagedSkill[] = [];
  for (const { key, skills } of byNode) {
    for (const skill of skills) {
      if (skill.local) {
        local.push({ key: `${key}:${skill.id}`, skill, ownerKey: key });
        continue;
      }
      const prev = shared.get(skill.id);
      if (!prev || skill.updatedMs > prev.skill.updatedMs) {
        shared.set(skill.id, { key: skill.id, skill });
      }
    }
  }
  return [...shared.values(), ...local].sort(
    (a, b) =>
      a.skill.name.localeCompare(b.skill.name) ||
      a.skill.id.localeCompare(b.skill.id) ||
      (a.ownerKey ?? "").localeCompare(b.ownerKey ?? ""),
  );
}

export function skillClientFor<T>(
  entry: Pick<ManagedSkill, "skill" | "ownerKey">,
  nodes: readonly { key: string; client: T }[],
  fallback: T | undefined,
): T | undefined {
  if (entry.skill.local && entry.ownerKey) {
    return nodes.find((n) => n.key === entry.ownerKey)?.client;
  }
  return fallback;
}

export function mergeSkills(lists: Skill[][]): Skill[] {
  return mergeManagedSkills(lists.map((skills, i) => ({ key: String(i), skills }))).map(
    (entry) => entry.skill,
  );
}

export function knownSkillAgents(models: Iterable<NodeModel>): KnownSkillAgent[] {
  const byId = new Map<string, string>();
  for (const m of models) {
    for (const a of m.agents) {
      if (!byId.has(a.id)) byId.set(a.id, a.name || a.id);
    }
    for (const a of m.missing) {
      if (!byId.has(a.id)) byId.set(a.id, a.name || a.id);
    }
  }
  return [...byId.entries()]
    .map(([id, name]) => ({ id, name }))
    .sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

export function emptySkillForm(): SkillForm {
  return {
    id: "",
    name: "",
    description: "",
    content:
      "---\nname: my-skill\ndescription: Describe when agents should use this skill.\n---\n\n# Instructions\n\n",
    files: [],
    enabled: true,
    agents: [],
    local: false,
    note: "",
  };
}

export function formFromSkill(skill: Skill): SkillForm {
  return {
    id: skill.id,
    name: skill.name,
    description: skill.description,
    content: skill.content,
    files: skill.files.map((f) => newSkillFileRow(f.path, f.content)),
    enabled: skill.enabled,
    agents: [...skill.agents],
    local: skill.local,
    note: skill.note,
  };
}

export type SkillFormValidation =
  | { ok: true; init: SaveSkillInit }
  | { ok: false; reason: "name" | "content" | "filePath" };

export function validSkillFilePath(raw: string): boolean {
  const p = raw.trim().replaceAll("\\", "/");
  if (!p || p.startsWith("/") || p.toLowerCase() === "skill.md") return false;
  const segs = p.split("/");
  return segs.every((s) => s !== "" && s !== "." && s !== ".." && !s.startsWith(".git"));
}

export function buildSaveSkillInit(form: SkillForm): SkillFormValidation {
  const name = form.name.trim().toLowerCase();
  if (!validSkillName(name)) return { ok: false, reason: "name" };
  if (!form.content.trim()) return { ok: false, reason: "content" };
  const files: { path: string; content: string }[] = [];
  const seen = new Set<string>();
  for (const row of form.files) {
    const p = row.path.trim().replaceAll("\\", "/");
    if (!p && !row.content) continue;
    if (!validSkillFilePath(p) || seen.has(p)) {
      return { ok: false, reason: "filePath" };
    }
    seen.add(p);
    files.push({ path: p, content: row.content });
  }
  return {
    ok: true,
    init: {
      id: form.id,
      name,
      description: form.description.trim(),
      content: form.content,
      files,
      enabled: form.enabled,
      agents: [...form.agents].sort(),
      local: form.local,
      note: form.note.trim(),
    },
  };
}

export function toggleSkillEnabledInit(skill: Skill, enabled: boolean): SaveSkillInit {
  return {
    id: skill.id,
    name: skill.name,
    description: skill.description,
    content: skill.content,
    files: skill.files.map((f) => ({ path: f.path, content: f.content })),
    enabled,
    agents: [...skill.agents],
    local: skill.local,
    note: skill.note,
  };
}

export function validGitRepoInput(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  if (trimmed.startsWith("https://")) {
    try {
      const u = new URL(trimmed);
      return u.host.length > 0 && u.pathname.split("/").filter(Boolean).length >= 2;
    } catch {
      return false;
    }
  }
  const segs = trimmed.replace(/^\/+|\/+$/g, "").split("/");
  return (
    segs.length >= 2 &&
    /^[A-Za-z0-9_.-]+$/.test(segs[0] ?? "") &&
    /^[A-Za-z0-9_.-]+$/.test(segs[1] ?? "")
  );
}

export function parseSkillNamesList(raw: string): string[] {
  return raw
    .split(/[,\n]/)
    .map((s) => s.trim().toLowerCase())
    .filter((s) => s.length > 0);
}

export function formatInstalls(count: bigint | number): string {
  const n = Number(count);
  if (!Number.isFinite(n) || n <= 0) return "";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1).replace(/\.0$/, "")}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1).replace(/\.0$/, "")}K`;
  return String(Math.round(n));
}

export function isRegistrySkillInstalled(skills: readonly Skill[], item: RegistrySkill): boolean {
  const slug = (item.skillId || item.name).trim().toLowerCase();
  const repo = item.source.trim().toLowerCase();
  return skills.some((s) => {
    if (s.name.toLowerCase() === slug) return true;
    if (
      s.source?.kind === "git" &&
      s.source.repo.toLowerCase() === repo &&
      s.name.toLowerCase() === item.name.trim().toLowerCase()
    ) {
      return true;
    }
    return false;
  });
}
