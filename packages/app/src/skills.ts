import { fromBinary, type MessageInitShape } from "@bufbuild/protobuf";
import type { Remote } from "@openvandra/keywire/state";
import { API, command, query } from "./api.ts";
import {
  type AdoptSkillSchema,
  type DiscoveredSkill,
  type ImportedGitSkills,
  type ImportGitSkillsSchema,
  type ProjectSkillOverrides,
  ProjectSkillOverridesSchema,
  type RegistrySkill,
  type SaveSkillSchema,
  type Skill,
  type SkillFile,
  SkillSchema,
  type SkillSettings,
  SkillSettingsSchema,
  type SkillSource,
  type SyncedGitSkill,
} from "./gen/vandra/app/v1/skills_pb.ts";

export const SKILLS = "skills";
export const SKILL_SETTINGS = "skill-settings";
export const SKILL_SETTINGS_ID = "network";
export const PROJECT_SKILL_OVERRIDES = "project-skill-overrides";

export const decodeSkill = (data: Uint8Array): Skill => fromBinary(SkillSchema, data);
export const decodeSkillSettings = (data: Uint8Array): SkillSettings =>
  fromBinary(SkillSettingsSchema, data);
export const decodeProjectSkillOverrides = (data: Uint8Array): ProjectSkillOverrides =>
  fromBinary(ProjectSkillOverridesSchema, data);

export {
  type DiscoveredSkill,
  type ImportedGitSkills,
  type ProjectSkillOverrides,
  ProjectSkillOverridesSchema,
  type RegistrySkill,
  type Skill,
  type SkillFile,
  SkillSchema,
  type SkillSettings,
  SkillSettingsSchema,
  type SkillSource,
  type SyncedGitSkill,
};

export type SaveSkillInit = MessageInitShape<typeof SaveSkillSchema>;
export type AdoptSkillInit = MessageInitShape<typeof AdoptSkillSchema>;
export type ImportGitSkillsInit = MessageInitShape<typeof ImportGitSkillsSchema>;
export type SkillSettingsInit = MessageInitShape<typeof SkillSettingsSchema>;
export type ProjectSkillOverridesInit = MessageInitShape<typeof ProjectSkillOverridesSchema>;

export async function listSkills(client: Pick<Remote, "query">): Promise<Skill[]> {
  const all: Skill[] = [];
  let cursor = "";
  for (let page = 0; page < 128; page++) {
    const out = await query(client, API.skillList, cursor ? { cursor } : {});
    all.push(...out.skills);
    if (!out.nextCursor || out.nextCursor === cursor) break;
    cursor = out.nextCursor;
  }
  return all;
}

export async function saveSkill(
  client: Pick<Remote, "command">,
  init: SaveSkillInit,
): Promise<Skill | undefined> {
  const out = await command(client, API.skillSave, init);
  return out.skill;
}

export async function deleteSkill(client: Pick<Remote, "command">, id: string): Promise<void> {
  await command(client, API.skillDelete, { id });
}

export async function discoverSkills(
  client: Pick<Remote, "query">,
  projectPath = "",
): Promise<DiscoveredSkill[]> {
  const out = await query(client, API.skillDiscover, { projectPath });
  return out.skills;
}

export async function adoptSkill(
  client: Pick<Remote, "command">,
  init: AdoptSkillInit,
): Promise<Skill | undefined> {
  const out = await command(client, API.skillAdopt, init);
  return out.skill;
}

export async function importGitSkills(
  client: Pick<Remote, "command">,
  init: ImportGitSkillsInit,
): Promise<ImportedGitSkills> {
  return command(client, API.skillImportGit, init);
}

export async function syncGitSkill(
  client: Pick<Remote, "command">,
  id: string,
): Promise<SyncedGitSkill> {
  return command(client, API.skillSyncGit, { id });
}

export async function searchSkillRegistry(
  client: Pick<Remote, "query">,
  q = "",
  limit = 20,
): Promise<RegistrySkill[]> {
  const out = await query(client, API.skillSearchRegistry, { query: q, limit });
  return out.skills;
}

export async function getSkillSettings(client: Pick<Remote, "query">): Promise<SkillSettings> {
  return query(client, API.skillSettingsGet, {});
}

export async function saveSkillSettings(
  client: Pick<Remote, "command">,
  settings: SkillSettingsInit,
): Promise<void> {
  await command(client, API.skillSettingsSave, { settings });
}

export async function setProjectSkillOverrides(
  client: Pick<Remote, "command">,
  path: string,
  overrides: ProjectSkillOverridesInit,
): Promise<void> {
  await command(client, API.projectSetSkillOverrides, { path, overrides });
}

export async function listProjectSkillOverrides(
  client: Pick<Remote, "query">,
): Promise<Record<string, ProjectSkillOverrides>> {
  const merged: Record<string, ProjectSkillOverrides> = {};
  let cursor = "";
  for (let page = 0; page < 64; page++) {
    const out = await query(client, API.projectListSkillOverrides, cursor ? { cursor } : {});
    Object.assign(merged, out.overrides);
    if (!out.nextCursor || out.nextCursor === cursor) break;
    cursor = out.nextCursor;
  }
  return merged;
}
