import { create } from "@bufbuild/protobuf";
import { SkillSchema } from "@vandra/app";
import { describe, expect, it } from "vitest";
import {
  buildSaveSkillInit,
  emptySkillForm,
  formatInstalls,
  formFromSkill,
  isRegistrySkillInstalled,
  mergeManagedSkills,
  mergeSkills,
  newSkillFileRow,
  parseSkillNamesList,
  skillClientFor,
  toggleSkillEnabledInit,
  validGitRepoInput,
  validSkillFilePath,
  validSkillName,
} from "./skills.ts";

describe("skills logic", () => {
  it("validates skill names and bundled file paths", () => {
    expect(validSkillName("code-review")).toBe(true);
    expect(validSkillName("go_lint_1")).toBe(true);
    expect(validSkillName("BadCase")).toBe(false);
    expect(validSkillName("-leading")).toBe(false);
    expect(validSkillName("")).toBe(false);

    expect(validSkillFilePath("scripts/check.sh")).toBe(true);
    expect(validSkillFilePath("references/guide.md")).toBe(true);
    expect(validSkillFilePath("../escape.txt")).toBe(false);
    expect(validSkillFilePath("/abs.txt")).toBe(false);
    expect(validSkillFilePath("SKILL.md")).toBe(false);
    expect(validSkillFilePath(".git/config")).toBe(false);
  });

  it("merges skills across Nodes keeping newest revision", () => {
    const oldOne = create(SkillSchema, { id: "a", name: "review", updatedMs: 10n });
    const newOne = create(SkillSchema, { id: "a", name: "review", updatedMs: 20n, enabled: true });
    const other = create(SkillSchema, { id: "b", name: "alpha", updatedMs: 5n });
    const merged = mergeSkills([[oldOne, other], [newOne]]);
    expect(merged.map((s) => s.name)).toEqual(["alpha", "review"]);
    expect(merged[1]?.enabled).toBe(true);
  });

  it("retains owning Node on Node-local skills so mutations route to the owner", () => {
    const shared = create(SkillSchema, { id: "s1", name: "shared", updatedMs: 10n, local: false });
    const localB = create(SkillSchema, {
      id: "l1",
      name: "local-on-b",
      updatedMs: 5n,
      local: true,
    });
    const managed = mergeManagedSkills([
      { key: "node-a", skills: [shared] },
      { key: "node-b", skills: [shared, localB] },
    ]);
    const localEntry = managed.find((m) => m.skill.id === "l1");
    const sharedEntry = managed.find((m) => m.skill.id === "s1");
    expect(localEntry?.ownerKey).toBe("node-b");
    expect(sharedEntry?.ownerKey).toBeUndefined();

    const nodes = [
      { key: "node-a", client: "client-a" },
      { key: "node-b", client: "client-b" },
    ];
    expect(skillClientFor(localEntry!, nodes, "client-a")).toBe("client-b");
    expect(skillClientFor(sharedEntry!, nodes, "client-a")).toBe("client-a");
    // Missing owning Node never silently falls back to Node A for a local skill.
    expect(skillClientFor(localEntry!, [nodes[0]!], "client-a")).toBeUndefined();
  });

  it("builds save payloads and preserves bundled files on toggle", () => {
    const form = {
      ...emptySkillForm(),
      name: "deploy-check",
      description: "Verify release readiness",
      content: "---\nname: deploy-check\n---\nRun checks.",
      files: [newSkillFileRow("scripts/check.sh", "#!/bin/sh\necho ok\n")],
      agents: ["codex", "claude"],
      local: true,
    };
    const built = buildSaveSkillInit(form);
    expect(built.ok).toBe(true);
    if (!built.ok) return;
    expect(built.init.agents).toEqual(["claude", "codex"]);
    expect(built.init.local).toBe(true);
    expect(built.init.files).toHaveLength(1);

    const skill = create(SkillSchema, {
      id: "aaaaaaaaaaaaaaaaaaaaaaaaaa",
      name: "deploy-check",
      description: "Verify release readiness",
      content: form.content,
      files: [{ path: "scripts/check.sh", content: "#!/bin/sh\necho ok\n" }],
      enabled: true,
      agents: ["claude", "codex"],
      local: true,
    });
    expect(formFromSkill(skill).files).toHaveLength(1);
    const toggled = toggleSkillEnabledInit(skill, false);
    expect(toggled.enabled).toBe(false);
    expect(toggled.files).toHaveLength(1);
    expect(toggled.local).toBe(true);
  });

  it("validates Git repo shorthand and HTTPS URLs", () => {
    expect(validGitRepoInput("owner/repo")).toBe(true);
    expect(validGitRepoInput("owner/repo/skills/review")).toBe(true);
    expect(validGitRepoInput("https://github.com/owner/repo")).toBe(true);
    expect(validGitRepoInput("https://github.com/owner/repo/tree/main/skills/review")).toBe(true);
    expect(validGitRepoInput("http://github.com/owner/repo")).toBe(false);
    expect(validGitRepoInput("just-one")).toBe(false);
    expect(parseSkillNamesList("alpha, beta\nGAMMA")).toEqual(["alpha", "beta", "gamma"]);
  });

  it("formats install counts and detects already-installed registry skills", () => {
    expect(formatInstalls(0n)).toBe("");
    expect(formatInstalls(850n)).toBe("850");
    expect(formatInstalls(12600n)).toBe("12.6K");
    expect(formatInstalls(4_915_735n)).toBe("4.9M");

    const installed = create(SkillSchema, {
      id: "a",
      name: "find-skills",
      source: { kind: "git", repo: "vercel-labs/skills" },
    });
    expect(
      isRegistrySkillInstalled([installed], {
        $typeName: "vandra.app.v1.RegistrySkill",
        id: "vercel-labs/skills/find-skills",
        name: "find-skills",
        skillId: "find-skills",
        source: "vercel-labs/skills",
        installs: 100n,
        official: true,
        installable: true,
        url: "https://skills.sh/vercel-labs/skills/find-skills",
      }),
    ).toBe(true);
    expect(
      isRegistrySkillInstalled([installed], {
        $typeName: "vandra.app.v1.RegistrySkill",
        id: "vercel-labs/agent-browser/agent-browser",
        name: "agent-browser",
        skillId: "agent-browser",
        source: "vercel-labs/agent-browser",
        installs: 100n,
        official: true,
        installable: true,
        url: "https://skills.sh/vercel-labs/agent-browser/agent-browser",
      }),
    ).toBe(false);
  });
});
