import { create, toBinary } from "@bufbuild/protobuf";
import {
  PluginConfigFieldSchema,
  PluginConfigSchema,
  PluginDetailSchema,
  PluginInstanceSchema,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { draftDisplayInput, parsePluginSchema } from "../views/pluginSchema.ts";
import {
  draftConflicts,
  keepableDraft,
  PluginDrafts,
  sameSchema,
  sameVersion,
  visibleDraft,
} from "./plugin-drafts.ts";
import { detailCacheKey, type PluginRemote, PluginsClient } from "./plugins.ts";

const enc = (value: unknown) => new TextEncoder().encode(JSON.stringify(value));

const SCHEMA_V1 = enc({
  type: "object",
  "x-ui": { version: 1 },
  properties: {
    limit: {
      type: "integer",
      title: "Limit",
      minimum: 0,
      maximum: 1000000,
      default: 300000,
      "x-ui": { scopes: ["node"] },
    },
    mode: {
      type: "string",
      title: "Mode",
      enum: ["brief", "full"],
      maxLength: 16,
      default: "brief",
      "x-ui": { scopes: ["node"] },
    },
    note: {
      type: "string",
      title: "Note",
      maxLength: 32,
      "x-ui": { scopes: ["node"], visibleWhen: { field: "mode", equals: "full" } },
    },
    token: {
      type: "string",
      title: "Token",
      maxLength: 64,
      secret: true,
      "x-ui": { scopes: ["node"] },
    },
  },
});

const SCHEMA_V2 = enc({
  type: "object",
  "x-ui": { version: 1 },
  properties: {
    limit: {
      type: "string",
      title: "Limit",
      maxLength: 16,
      "x-ui": { scopes: ["node"] },
    },
    mode: {
      type: "string",
      title: "Mode",
      enum: ["brief", "full"],
      maxLength: 16,
      default: "brief",
      "x-ui": { scopes: ["node"] },
    },
  },
});

function makeConfig(opts?: {
  revision?: string;
  schemaRevision?: string;
  schemaJson?: Uint8Array;
  limitLocal?: number;
  modeLocal?: string;
  limitEditable?: boolean;
  modeEditable?: boolean;
  noteEditable?: boolean;
}) {
  const limitEditable = opts?.limitEditable ?? true;
  const modeEditable = opts?.modeEditable ?? true;
  const noteEditable = opts?.noteEditable ?? true;
  const modeLocal = opts?.modeLocal;
  return create(PluginConfigSchema, {
    scope: "node",
    revision: opts?.revision ?? "r1",
    schemaRevision: opts?.schemaRevision ?? "s1",
    schemaJson: opts?.schemaJson ?? SCHEMA_V1,
    fields: [
      create(PluginConfigFieldSchema, {
        name: "limit",
        localJson: opts?.limitLocal !== undefined ? enc(opts.limitLocal) : new Uint8Array(),
        effectiveJson: enc(opts?.limitLocal ?? 300000),
        restoreJson: enc(300000),
        source: opts?.limitLocal !== undefined ? "node" : "default",
        editable: limitEditable,
        visible: true,
      }),
      create(PluginConfigFieldSchema, {
        name: "mode",
        localJson: modeLocal !== undefined ? enc(modeLocal) : new Uint8Array(),
        effectiveJson: enc(modeLocal ?? "brief"),
        restoreJson: enc("brief"),
        source: modeLocal !== undefined ? "node" : "default",
        editable: modeEditable,
        visible: true,
      }),
      create(PluginConfigFieldSchema, {
        name: "note",
        effectiveJson: new Uint8Array(),
        restoreJson: new Uint8Array(),
        editable: noteEditable,
        visible: modeLocal === "full",
      }),
      create(PluginConfigFieldSchema, {
        name: "token",
        editable: false,
        secretSet: true,
        visible: true,
      }),
    ],
  });
}

function makeDetail(config = makeConfig(), generation = "g1") {
  return create(PluginDetailSchema, {
    plugin: create(PluginInstanceSchema, {
      id: "sample-plugin",
      name: "Sample",
      kind: "other",
      generation,
      enabled: true,
      hosted: true,
    }),
    config,
  });
}

test("schemaRevision change hides old drafts and blocks carryover, updates, and cross-version submits", async () => {
  const client = new PluginsClient();
  const key = detailCacheKey("net-1", "node-1", "sample-plugin");
  const v1 = makeConfig({ revision: "r1", schemaRevision: "s1", limitLocal: 240000 });
  const v2 = makeConfig({
    revision: "r2",
    schemaRevision: "s2",
    schemaJson: SCHEMA_V2,
    limitLocal: 240000,
  });
  const mutatedBytes = makeConfig({
    revision: "r1",
    schemaRevision: "s1",
    schemaJson: SCHEMA_V2,
    limitLocal: 240000,
  });

  client.seedDetail("net-1", "node-1", "sample-plugin", makeDetail(v1));
  expect(
    client.drafts.update(key, v1, "g1", {
      limit: { kind: "set", value: "180000" },
      mode: { kind: "set", value: "full" },
    }),
  ).toBe(true);

  const edit = client.drafts.get(key)!;
  expect(sameSchema(edit.base, v2)).toBe(false);
  expect(sameSchema(edit.base, mutatedBytes)).toBe(false);
  expect(sameVersion(edit, v2, "g1")).toBe(false);
  expect(sameVersion(edit, mutatedBytes, "g1")).toBe(false);
  expect(visibleDraft(edit, v2)).toEqual({});
  expect(draftConflicts(edit, v2)).toEqual([]);
  expect(keepableDraft(edit, v2)).toEqual({});

  const parsedV2 = parsePluginSchema(v2.schemaJson);
  if (!parsedV2.ok) throw new Error("Invalid v2 fixture");
  expect(
    draftDisplayInput(
      parsedV2.schema.byName.get("mode")!,
      v2.fields.find((f) => f.name === "mode"),
      visibleDraft(edit, v2),
    ),
  ).toBe("brief");

  // Cross-version carryover and direct updates onto the stale key must fail without rebasing.
  expect(client.drafts.keepNonConflicting(key, v2, "g1")).toBe(false);
  expect(client.drafts.update(key, v2, "g1", { mode: { kind: "set", value: "full" } })).toBe(false);
  expect(client.drafts.get(key)?.base.schemaRevision).toBe("s1");

  let sends = 0;
  const remote: PluginRemote = {
    pendingCommands: () => [],
    query: async () => toBinary(PluginDetailSchema, makeDetail(v2)),
    command: async () => {
      sends++;
      return { accepted: true as const };
    },
    outcome: async () => ({ state: "unknown" as const, epoch: new Uint8Array() }),
  };
  await client.refreshDetail("net-1", "node-1", "sample-plugin", remote);
  await expect(
    client.configure("net-1", "node-1", remote, {
      instance: "sample-plugin",
      generation: "g1",
      target: { scope: "node" },
      schemaRevision: "s2",
      expectedRevision: "r2",
      set: { mode: "full" },
      unset: [],
    }),
  ).rejects.toThrow("Review");
  expect(sends).toBe(0);

  // Only after explicit discard can a fresh draft be created on the new schema.
  client.drafts.discard(key);
  expect(client.drafts.update(key, v2, "g1", { mode: { kind: "set", value: "full" } })).toBe(true);
  expect(client.drafts.get(key)?.base.schemaRevision).toBe("s2");
});

test("revoking edit permission hides revoked fields, drops hidden children, and blocks submit until resolved", async () => {
  const client = new PluginsClient();
  const key = detailCacheKey("net-1", "node-1", "sample-plugin");
  const editable = makeConfig({ revision: "r1", limitLocal: 240000 });
  client.seedDetail("net-1", "node-1", "sample-plugin", makeDetail(editable));

  expect(
    client.drafts.update(key, editable, "g1", {
      limit: { kind: "set", value: "180000" },
      mode: { kind: "set", value: "full" },
      note: { kind: "set", value: "kept" },
    }),
  ).toBe(true);

  // Revoke permission on limit only, without bumping revision or schemaRevision.
  const limitRevoked = makeConfig({
    revision: "r1",
    limitLocal: 240000,
    limitEditable: false,
  });
  const edit = client.drafts.get(key)!;
  expect(sameVersion(edit, limitRevoked, "g1")).toBe(false);
  expect(Object.keys(visibleDraft(edit, limitRevoked))).toEqual(["mode", "note"]);
  expect(draftConflicts(edit, limitRevoked).map((c) => c.name)).toEqual(["mode", "note"]);
  expect(Object.keys(keepableDraft(edit, limitRevoked))).toEqual(["mode", "note"]);

  let sends = 0;
  const remote: PluginRemote = {
    pendingCommands: () => [],
    query: async () => toBinary(PluginDetailSchema, makeDetail(limitRevoked)),
    command: async () => {
      sends++;
      return { accepted: true as const };
    },
    outcome: async () => ({ state: "unknown" as const, epoch: new Uint8Array() }),
  };
  await client.refreshDetail("net-1", "node-1", "sample-plugin", remote);
  await expect(
    client.configure("net-1", "node-1", remote, {
      instance: "sample-plugin",
      generation: "g1",
      target: { scope: "node" },
      schemaRevision: "s1",
      expectedRevision: "r1",
      set: { limit: 180000 },
      unset: [],
    }),
  ).rejects.toThrow("Review");
  expect(sends).toBe(0);

  // Revoking parent condition field hides its dependent child and prevents orphan carryover.
  const modeRevoked = makeConfig({
    revision: "r1",
    limitLocal: 240000,
    limitEditable: false,
    modeEditable: false,
    noteEditable: true,
  });
  expect(keepableDraft(edit, modeRevoked)).toEqual({});
  expect(client.drafts.keepNonConflicting(key, modeRevoked, "g1")).toBe(false);

  // Full read-only revocation hides everything and refuses new draft writes.
  const allReadOnly = makeConfig({
    revision: "r1",
    limitLocal: 240000,
    limitEditable: false,
    modeEditable: false,
    noteEditable: false,
  });
  expect(visibleDraft(edit, allReadOnly)).toEqual({});
  expect(draftConflicts(edit, allReadOnly)).toEqual([]);
  expect(keepableDraft(edit, allReadOnly)).toEqual({});
  expect(client.drafts.keepNonConflicting(key, allReadOnly, "g1")).toBe(false);
  expect(
    client.drafts.update("fresh-ro", allReadOnly, "g1", {
      limit: { kind: "set", value: "100" },
    }),
  ).toBe(false);
  expect(client.drafts.get("fresh-ro")).toBeUndefined();

  // Resolving against partial revocation keeps only still-editable fields.
  expect(client.drafts.keepNonConflicting(key, limitRevoked, "g1")).toBe(true);
  expect(Object.keys(client.drafts.get(key)!.fields)).toEqual(["mode", "note"]);
  expect(sameVersion(client.drafts.get(key)!, limitRevoked, "g1")).toBe(true);
});

test("acknowledge never rebases across schema revisions and drops newly read-only leftovers", () => {
  const drafts = new PluginDrafts();
  let notifications = 0;
  drafts.watch(() => {
    notifications++;
  });

  const v1 = makeConfig({ revision: "r1", schemaRevision: "s1", limitLocal: 240000 });
  const submitted = { limit: { kind: "set", value: "180000" } } as const;
  const leftover = { mode: { kind: "set", value: "full" } } as const;

  // Schema revision changed during save: submitted entry is consumed, leftover stays on s1 (blocked on s2).
  drafts.update("schema-change", v1, "g1", { ...submitted, ...leftover });
  const v2 = makeConfig({
    revision: "r2",
    schemaRevision: "s2",
    schemaJson: SCHEMA_V2,
    limitLocal: 180000,
  });
  drafts.acknowledge("schema-change", submitted, v2, "g1");
  const afterSchema = drafts.get("schema-change")!;
  expect(afterSchema.base.schemaRevision).toBe("s1");
  expect(afterSchema.fields).toEqual(leftover);
  expect(sameVersion(afterSchema, v2, "g1")).toBe(false);
  expect(visibleDraft(afterSchema, v2)).toEqual({});
  expect(drafts.keepNonConflicting("schema-change", v2, "g1")).toBe(false);

  // Same schema and generation, but leftover field lost edit permission: dropped and watchers notified.
  drafts.update("revoked-leftover", v1, "g1", { ...submitted, ...leftover });
  const beforeNotify = notifications;
  const r2ModeRevoked = makeConfig({
    revision: "r2",
    schemaRevision: "s1",
    limitLocal: 180000,
    modeEditable: false,
  });
  drafts.acknowledge("revoked-leftover", submitted, r2ModeRevoked, "g1");
  expect(drafts.get("revoked-leftover")).toBeUndefined();
  expect(notifications).toBeGreaterThan(beforeNotify);

  // Working path: same schema conflict keeps non-conflicting editable edits onto the new revision.
  drafts.update("normal-conflict", v1, "g1", { ...submitted, ...leftover });
  const r2ChangedLimit = makeConfig({
    revision: "r2",
    schemaRevision: "s1",
    limitLocal: 190000,
  });
  expect(drafts.keepNonConflicting("normal-conflict", r2ChangedLimit, "g1")).toBe(true);
  expect(drafts.get("normal-conflict")?.base.revision).toBe("r2");
  expect(drafts.get("normal-conflict")?.fields).toEqual(leftover);
  expect(sameVersion(drafts.get("normal-conflict")!, r2ChangedLimit, "g1")).toBe(true);
});
