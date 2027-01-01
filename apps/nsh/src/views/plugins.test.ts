import { create } from "@bufbuild/protobuf";
import {
  AdmissionSettingsSchema,
  AgentSchema,
  AgentState,
  PasswordSchema,
  PluginConfigFieldSchema,
  PluginConfigSchema,
  PluginGrantSchema,
  PluginInstanceSchema,
  type RouterSettings,
  SessionSchema,
  SessionState,
} from "@vandra/app";
import { expect, test } from "nsh/test";
import { PluginDrafts } from "../client/plugin-drafts.ts";
import {
  buildCustomAgentRows,
  canStop,
  confirmationMatches,
  isDangerousPlugin,
  matchesConfirmationPhrase,
  permissionState,
  pluginDisableGuard,
  routerSelected,
  runtimeAllowed,
} from "./pluginGuards.ts";
import { PLUGIN_LOCALES, type PluginLocale, type PluginMessageKey, pt } from "./pluginMessages.ts";
import {
  decodeConfigScalar,
  detectConfigConflicts,
  effectiveDraftValue,
  indexConfigFields,
  isSchemaFieldVisible,
  keepNonConflictingDraft,
  parsePluginSchema,
  setDraftField,
  supportsSessionConfig,
  tableRows,
  tableValue,
  unsetDraftField,
  validatePluginDraft,
  visiblePluginGroups,
} from "./pluginSchema.ts";
import { pluginGroupOf, sanitizePluginText } from "./pluginText.ts";

const enc = (value: unknown) => new TextEncoder().encode(JSON.stringify(value));

const FULL_SCHEMA = enc({
  type: "object",
  "x-ui": {
    version: 1,
    groups: [
      { id: "main", title: "Main" },
      { id: "adv", title: "Advanced", advanced: true },
    ],
  },
  required: ["mode"],
  properties: {
    enabled: {
      type: "boolean",
      title: "Enabled",
      default: false,
      "x-ui": { group: "main", scopes: ["node", "session"] },
    },
    limit: {
      type: "integer",
      title: "Limit",
      minimum: 0,
      maximum: 1000000,
      default: 300000,
      "x-ui": { group: "main", unit: "tokens", scopes: ["node", "session"] },
    },
    mode: {
      type: "string",
      title: "Mode",
      enum: ["brief", "full"],
      maxLength: 16,
      default: "brief",
      "x-ui": { group: "main", scopes: ["node", "session"] },
    },
    note: {
      type: "string",
      title: "Note",
      maxLength: 10,
      "x-ui": {
        group: "adv",
        scopes: ["node", "session"],
        visibleWhen: { field: "mode", equals: "full" },
      },
    },
    provider: {
      type: "string",
      title: "Provider",
      maxLength: 64,
      "x-ui": { group: "adv", scopes: ["session"], control: "provider" },
    },
    model: {
      type: "string",
      title: "Model",
      maxLength: 64,
      "x-ui": { group: "adv", scopes: ["session"], control: "model", provider: "provider" },
    },
    secretKey: {
      type: "string",
      title: "Secret key",
      maxLength: 64,
      secret: true,
      "x-ui": { group: "adv", scopes: ["node"] },
    },
  },
});

function sampleConfig(overrides?: {
  limitLocal?: number;
  modeLocal?: string;
  secretSet?: boolean;
}) {
  return create(PluginConfigSchema, {
    scope: "session",
    sessionId: "sess-1",
    revision: "r1",
    parentRevision: "p1",
    schemaRevision: "s1",
    schemaJson: FULL_SCHEMA,
    fields: [
      create(PluginConfigFieldSchema, {
        name: "enabled",
        effectiveJson: enc(false),
        restoreJson: enc(false),
        source: "default",
        editable: true,
        visible: true,
      }),
      create(PluginConfigFieldSchema, {
        name: "limit",
        localJson:
          overrides?.limitLocal !== undefined ? enc(overrides.limitLocal) : new Uint8Array(),
        effectiveJson: enc(overrides?.limitLocal ?? 300000),
        restoreJson: enc(300000),
        source: overrides?.limitLocal !== undefined ? "session" : "node",
        editable: true,
        visible: true,
      }),
      create(PluginConfigFieldSchema, {
        name: "mode",
        localJson: overrides?.modeLocal !== undefined ? enc(overrides.modeLocal) : new Uint8Array(),
        effectiveJson: enc(overrides?.modeLocal ?? "brief"),
        restoreJson: enc("brief"),
        source: overrides?.modeLocal !== undefined ? "session" : "default",
        editable: true,
        visible: true,
      }),
      create(PluginConfigFieldSchema, {
        name: "note",
        effectiveJson: new Uint8Array(),
        restoreJson: new Uint8Array(),
        editable: true,
        visible: overrides?.modeLocal === "full",
      }),
      create(PluginConfigFieldSchema, {
        name: "provider",
        localJson: enc("east"),
        effectiveJson: enc("east"),
        restoreJson: new Uint8Array(),
        source: "session",
        editable: true,
        visible: true,
      }),
      create(PluginConfigFieldSchema, {
        name: "model",
        localJson: enc("fast"),
        effectiveJson: enc("fast"),
        restoreJson: new Uint8Array(),
        source: "session",
        editable: true,
        visible: true,
      }),
      create(PluginConfigFieldSchema, {
        name: "secretKey",
        editable: false,
        reason: "this setting cannot be changed here yet",
        secretSet: overrides?.secretSet ?? true,
        visible: true,
      }),
    ],
  });
}

test("schema v1 parses valid declarations and rejects unknown rules, cycles, and bad types", () => {
  const ok = parsePluginSchema(FULL_SCHEMA);
  expect(ok.ok).toBe(true);
  if (!ok.ok) return;
  expect(ok.schema.groups.map((g) => g.id)).toEqual(["main", "adv"]);
  expect(ok.schema.fields.map((f) => f.name)).toEqual([
    "enabled",
    "limit",
    "mode",
    "note",
    "provider",
    "model",
    "secretKey",
  ]);

  // Unknown version, unknown keyword, cyclic visibleWhen, secret condition, unknown control -> unsupported.
  const badSchemas = [
    enc({ type: "object", "x-ui": { version: 2 }, properties: {} }),
    enc({
      type: "object",
      "x-ui": { version: 1, customRenderer: "<script>" },
      properties: { a: { type: "boolean", title: "A", "x-ui": { scopes: ["node"] } } },
    }),
    enc({
      type: "object",
      "x-ui": { version: 1 },
      properties: {
        a: {
          type: "boolean",
          title: "A",
          "x-ui": { scopes: ["node"], visibleWhen: { field: "b", equals: true } },
        },
        b: {
          type: "boolean",
          title: "B",
          "x-ui": { scopes: ["node"], visibleWhen: { field: "a", equals: true } },
        },
      },
    }),
    enc({
      type: "object",
      "x-ui": { version: 1 },
      properties: {
        s: {
          type: "string",
          title: "S",
          maxLength: 16,
          secret: true,
          "x-ui": { scopes: ["node"] },
        },
        x: {
          type: "boolean",
          title: "X",
          "x-ui": { scopes: ["node"], visibleWhen: { field: "s", equals: "1" } },
        },
      },
    }),
    enc({
      type: "object",
      "x-ui": { version: 1 },
      required: ["s"],
      properties: {
        s: {
          type: "string",
          title: "S",
          maxLength: 16,
          secret: true,
          "x-ui": { scopes: ["node"] },
        },
      },
    }),
    enc({
      type: "object",
      "x-ui": { version: 1 },
      properties: {
        x: {
          type: "string",
          title: "X",
          maxLength: 16,
          "x-ui": { scopes: ["node"], control: "html" },
        },
      },
    }),
  ];
  for (const raw of badSchemas) {
    expect(parsePluginSchema(raw)).toEqual({ ok: false, reason: "unsupported" });
  }
});

test("integer validation rejects empty string and out-of-range while preserving explicit zero", () => {
  const parsed = parsePluginSchema(FULL_SCHEMA);
  expect(parsed.ok).toBe(true);
  if (!parsed.ok) return;
  const states = indexConfigFields(sampleConfig());

  // Empty string is NOT coerced to 0.
  const emptyDraft = setDraftField(parsed.schema, states, {}, "limit", "");
  const emptyVal = validatePluginDraft(parsed.schema, states, emptyDraft);
  expect(emptyVal.valid).toBe(false);
  expect(emptyVal.errors.limit).toEqual({ code: "integer" });

  // Out of bounds fails range check.
  const highDraft = setDraftField(parsed.schema, states, {}, "limit", "1000001");
  const highVal = validatePluginDraft(parsed.schema, states, highDraft);
  expect(highVal.valid).toBe(false);
  expect(highVal.errors.limit).toEqual({ code: "range", min: 0, max: 1000000 });

  // Explicit 0 is accepted and sent as 0.
  const zeroDraft = setDraftField(parsed.schema, states, {}, "limit", "0");
  const zeroVal = validatePluginDraft(parsed.schema, states, zeroDraft);
  expect(zeroVal.valid).toBe(true);
  expect(zeroVal.set).toEqual({ limit: 0 });
});

test("visibleWhen, restore inheritance, provider/model cascade, and secret write-only", () => {
  const parsed = parsePluginSchema(FULL_SCHEMA);
  expect(parsed.ok).toBe(true);
  if (!parsed.ok) return;
  const states = indexConfigFields(sampleConfig({ limitLocal: 180000 }));
  const catalog = {
    providers: [
      { id: "east", models: ["fast", "deep"] },
      { id: "west", models: ["lite"] },
    ],
  };

  // Hidden field starts invisible; setting mode=full makes it visible.
  expect(isSchemaFieldVisible(parsed.schema, states, {}, "note")).toBe(false);
  let draft = setDraftField(parsed.schema, states, {}, "mode", "full");
  expect(isSchemaFieldVisible(parsed.schema, states, draft, "note")).toBe(true);
  draft = setDraftField(parsed.schema, states, draft, "note", "hello");
  // Switching back to brief hides note and omits hidden edit from patch.
  draft = setDraftField(parsed.schema, states, draft, "mode", "brief");
  expect(isSchemaFieldVisible(parsed.schema, states, draft, "note")).toBe(false);
  const hiddenVal = validatePluginDraft(parsed.schema, states, draft, catalog);
  expect(hiddenVal.set.note).toBeUndefined();

  // Changing provider clears dependent model so stale pair is not sent.
  const switched = setDraftField(parsed.schema, states, {}, "provider", "west");
  expect(switched.model).toEqual({ kind: "unset" });
  const switchedVal = validatePluginDraft(parsed.schema, states, switched, catalog);
  expect(switchedVal.valid).toBe(true);
  expect(switchedVal.set).toEqual({ provider: "west" });
  expect(switchedVal.unset).toEqual(["model"]);

  // Restore clears local override and previews inherited value.
  const restored = unsetDraftField(parsed.schema, states, {}, "limit");
  expect(
    effectiveDraftValue(parsed.schema.byName.get("limit")!, states.get("limit"), restored),
  ).toBe(300000);
  const restoredVal = validatePluginDraft(parsed.schema, states, restored, catalog);
  expect(restoredVal.valid).toBe(true);
  expect(restoredVal.unset).toEqual(["limit"]);

  // Secret fields cannot be written into drafts or patches and never return readable values.
  const secretAttempt = setDraftField(parsed.schema, states, {}, "secretKey", "super-secret");
  expect(secretAttempt.secretKey).toBeUndefined();
  expect(decodeConfigScalar(states.get("secretKey")?.localJson)).toBeUndefined();
  expect(decodeConfigScalar(states.get("secretKey")?.effectiveJson)).toBeUndefined();
  expect(states.get("secretKey")?.secretSet).toBe(true);
});

test("group membership follows Node visibility and draft changes along a condition chain", () => {
  const parsed = parsePluginSchema(
    enc({
      type: "object",
      "x-ui": {
        version: 1,
        groups: [
          { id: "queue", title: "Queue", advanced: true },
          { id: "main", title: "Main" },
        ],
      },
      properties: {
        enabled: { type: "boolean", title: "Enabled", "x-ui": { scopes: ["node"] } },
        limit: {
          type: "integer",
          title: "Limit",
          "x-ui": {
            group: "main",
            scopes: ["node"],
            visibleWhen: { field: "enabled", equals: true },
          },
        },
        mode: {
          type: "boolean",
          title: "Mode",
          "x-ui": { group: "main", scopes: ["node"], advanced: true },
        },
        priority: {
          type: "boolean",
          title: "Priority",
          "x-ui": { group: "queue", scopes: ["node"], visibleWhen: { field: "limit", equals: 0 } },
        },
      },
    }),
  );
  if (!parsed.ok) throw new Error("Invalid fixture schema");
  const { schema } = parsed;
  const states = new Map(
    schema.fields.map(({ name }) => [
      name,
      create(PluginConfigFieldSchema, {
        name,
        visible: name === "enabled" || name === "mode",
        editable: true,
        effectiveJson: enc(name === "limit" ? 0 : false),
      }),
    ]),
  );
  const initial = visiblePluginGroups(schema, states, {});
  expect(initial.basic.map((group) => group.id)).toEqual([""]);
  expect(initial.advanced.map((group) => group.id)).toEqual(["main"]);

  const enabled = setDraftField(schema, states, {}, "enabled", true);
  states.get("enabled")!.editable = false;
  expect(visiblePluginGroups(schema, states, enabled)).toEqual(initial);
  expect(validatePluginDraft(schema, states, enabled).set).toEqual({});
  states.get("enabled")!.editable = true;
  const groups = visiblePluginGroups(schema, states, enabled);
  expect(groups.basic.map((group) => group.id)).toEqual(["", "main"]);
  expect(groups.advanced.map((group) => group.id)).toEqual(["queue", "main"]);
  expect(groups.basic[1]?.fields.map((field) => field.name)).toEqual(["limit"]);
  expect(groups.advanced[1]?.fields.map((field) => field.name)).toEqual(["mode"]);

  const changed = setDraftField(schema, states, enabled, "priority", true);
  const hidden = setDraftField(schema, states, changed, "limit", "1");
  expect(visiblePluginGroups(schema, states, hidden).advanced).toEqual(initial.advanced);
  expect(validatePluginDraft(schema, states, hidden).set).toEqual({ enabled: true, limit: 1 });
});

test("drafts cannot reveal or submit fields omitted or hidden by the Node", () => {
  const parsed = parsePluginSchema(FULL_SCHEMA);
  if (!parsed.ok) throw new Error("Invalid fixture schema");
  const { schema } = parsed;
  const states = new Map(indexConfigFields(sampleConfig()));
  const draft = setDraftField(schema, states, {}, "limit", "0");
  states.get("limit")!.editable = false;
  expect(validatePluginDraft(schema, states, draft).set).toEqual({});
  states.get("limit")!.editable = true;
  states.get("limit")!.visible = false;
  states.delete("enabled");
  expect(isSchemaFieldVisible(schema, states, draft, "enabled")).toBe(false);
  expect(validatePluginDraft(schema, states, draft).set).toEqual({});
});

test("conflict detection separates conflicted edits from non-conflicting edits", () => {
  const parsed = parsePluginSchema(FULL_SCHEMA);
  expect(parsed.ok).toBe(true);
  if (!parsed.ok) return;
  const before = sampleConfig({ limitLocal: 240000, modeLocal: "brief" });
  const server = sampleConfig({ limitLocal: 190000, modeLocal: "brief" });
  const states = indexConfigFields(before);
  let draft = setDraftField(parsed.schema, states, {}, "limit", "210000");
  draft = setDraftField(parsed.schema, states, draft, "mode", "full");

  const conflicts = detectConfigConflicts(parsed.schema, before, server, draft);
  expect(conflicts.find((c) => c.name === "limit")?.conflicted).toBe(true);
  expect(conflicts.find((c) => c.name === "mode")?.conflicted).toBe(false);

  const kept = keepNonConflictingDraft(conflicts, draft);
  expect(kept.limit).toBeUndefined();
  expect(kept.mode).toEqual({ kind: "set", value: "full" });
});

test("conflicts omit untouched fields and distinguish cleared text from resets", () => {
  const parsed = parsePluginSchema(FULL_SCHEMA);
  if (!parsed.ok) throw new Error("Invalid fixture schema");
  const before = sampleConfig({ limitLocal: 240000, modeLocal: "full" });
  const server = sampleConfig({ limitLocal: 190000, modeLocal: "brief" });
  const states = indexConfigFields(before);
  expect(detectConfigConflicts(parsed.schema, before, server, {})).toEqual([]);

  const cleared = setDraftField(parsed.schema, states, {}, "note", "");
  const edits = detectConfigConflicts(parsed.schema, before, server, cleared);
  expect(edits.map((edit) => edit.name)).toEqual(["note"]);
  expect(edits[0]?.mine).toBe("");
  expect(edits[0]?.mineUnset).toBe(false);

  const restored = unsetDraftField(parsed.schema, states, {}, "limit");
  const resets = detectConfigConflicts(parsed.schema, before, server, restored);
  expect(resets.map((edit) => edit.name)).toEqual(["limit"]);
  expect(resets[0]?.mineUnset).toBe(true);
  expect(resets[0]?.conflicted).toBe(true);
});

test("disable and revoke confirmations cover lockout, dangerous plugins and untrusted text", () => {
  // Agent disable requires "stops agent" and counts active sessions.
  const agentGuard = pluginDisableGuard(
    create(PluginInstanceSchema, { id: "claude", kind: "agent" }),
    {
      sessions: [
        create(SessionSchema, {
          id: "s1",
          title: "Alpha",
          agent: "claude",
          state: SessionState.IDLE,
        }),
        create(SessionSchema, {
          id: "s2",
          title: "Archived",
          agent: "claude",
          unlisted: true,
          state: SessionState.IDLE,
        }),
      ],
    },
  );
  expect(agentGuard.requiredPhrase).toBe("stops agent");
  expect(agentGuard.activeSessionCount).toBe(1);
  expect(matchesConfirmationPhrase(agentGuard.requiredPhrase, "stops agent")).toBe(true);
  expect(matchesConfirmationPhrase(agentGuard.requiredPhrase, "stop agent")).toBe(false);

  // Sole admission method warns about lockout risk and requires "stops admission".
  const soleAdmission = pluginDisableGuard(
    create(PluginInstanceSchema, { id: "password", kind: "admission" }),
    { password: create(PasswordSchema, { enabled: true }), admissionMethods: [] },
  );
  expect(soleAdmission.requiredPhrase).toBe("stops admission");
  expect(soleAdmission.lockoutRisk).toBe("sole-method");

  // Unverified admission warns too.
  const unverifiedAdmission = pluginDisableGuard(
    create(PluginInstanceSchema, { id: "oidc", kind: "admission" }),
    { admissionVerified: false },
  );
  expect(unverifiedAdmission.lockoutRisk).toBe("unverified");

  // Alternative sign-in lowers lockout risk to none and names alternative.
  const withAlternative = pluginDisableGuard(
    create(PluginInstanceSchema, { id: "oidc", kind: "admission" }),
    {
      password: create(PasswordSchema, { enabled: true }),
      admissionMethods: [
        create(AdmissionSettingsSchema, { id: "oidc", enabled: true, active: true }),
      ],
    },
  );
  expect(withAlternative.lockoutRisk).toBe("none");
  expect(withAlternative.alternativeMethods).toEqual(["Password"]);

  for (const guard of [soleAdmission, unverifiedAdmission]) {
    expect(canStop(guard, "stops admission")).toBe(false);
    expect(runtimeAllowed("disable", true, true, true, guard)).toBe(false);
    expect(runtimeAllowed("revoke", true, true, true, guard)).toBe(false);
  }
  expect(canStop(withAlternative, "stops admission")).toBe(true);
  expect(pluginDisableGuard({ id: "agent", kind: "agent" }, {}).activeSessionCount).toBeUndefined();

  // Dangerous plugin is always detected by app-owned logic.
  expect(
    isDangerousPlugin(create(PluginInstanceSchema, { id: "dangerous", kind: "approvals" })),
  ).toBe(true);

  // Untrusted text strips control chars and bidi overrides.
  expect(sanitizePluginText("Bad\u202eName\x00\n\t<b>bold</b>")).toBe("Bad Name <b>bold</b>");
  expect(pluginGroupOf("sample", "events", "automation")).toBe("automation");
});

test("custom-path agents are listed read-only without duplicating shipped plugins", () => {
  const shipped = [create(PluginInstanceSchema, { id: "claude", kind: "agent" })];
  const agents = [
    create(AgentSchema, { id: "claude", name: "Claude Code", state: AgentState.READY }),
    create(AgentSchema, {
      id: "custom-tool",
      name: "Local\u202eAgent",
      version: "1.2",
      state: AgentState.READY,
    }),
  ];
  const rows = buildCustomAgentRows(shipped, agents);
  expect(rows.length).toBe(1);
  expect(rows[0]!.id).toBe("custom-tool");
  expect(rows[0]!.name).toBe("Local Agent");
  expect(rows[0]!.ready).toBe(true);
});

test("all four locales define every plugin message key with matching placeholders", () => {
  const locales: readonly PluginLocale[] = ["en", "zh-Hans", "ja", "ko"];
  const keys = Object.keys(PLUGIN_LOCALES.en) as PluginMessageKey[];
  const placeholders = (text: string) =>
    [...text.matchAll(/\{([a-zA-Z0-9_]+)\}/g)].map((m) => m[1]).sort();

  for (const key of keys) {
    const expectedParams = placeholders(PLUGIN_LOCALES.en[key]);
    for (const locale of locales) {
      const value = PLUGIN_LOCALES[locale][key];
      expect(typeof value).toBe("string");
      expect(value.trim().length).toBeGreaterThan(0);
      expect(placeholders(value)).toEqual(expectedParams);
    }
  }
  expect(pt("plugins.title", undefined, "zh-Hans")).toBe("插件");
  expect(pt("plugins.title", undefined, "ja")).toBe("プラグイン");
  expect(pt("plugins.title", undefined, "ko")).toBe("플러그인");
  expect(pt("plugins.secret.dedicated", undefined, "en")).toBe(
    "This setting can't be changed here yet.",
  );
});

test("permission state considers every scope and expires at the exact boundary", () => {
  const grant = (expiresMs: bigint, revoked = false) =>
    create(PluginGrantSchema, { permission: "read", expiresMs, revoked });
  const mixed = [grant(0n, true), grant(10n), grant(20n)];
  expect(permissionState(mixed, "read", 19)).toBe("granted");
  expect(permissionState(mixed, "read", 20)).toBe("expired");
  expect(permissionState([...mixed, grant(0n)], "read", 21)).toBe("granted");
  expect(permissionState([grant(0n, true)], "read", 1)).toBe("revoked");
  expect(permissionState(mixed, "write", 1)).toBe("requested");
});

test("session settings follow the schema and runtime controls follow capabilities", () => {
  const config = sampleConfig();
  expect(supportsSessionConfig(config)).toBe(true);
  config.schemaJson = enc({
    type: "object",
    "x-ui": { version: 1 },
    properties: {
      note: { type: "string", title: "Note", maxLength: 10, "x-ui": { scopes: ["node"] } },
    },
  });
  expect(supportsSessionConfig(config)).toBe(false);
  const guard = pluginDisableGuard({ id: "other", kind: "other" }, {});
  expect(runtimeAllowed("enable", true, false, true, guard)).toBe(false);
  expect(runtimeAllowed("restart", true, false, true, guard)).toBe(true);
  expect(runtimeAllowed("retry", true, true, false, guard)).toBe(false);
  expect(runtimeAllowed("enable", undefined, undefined, undefined, guard)).toBe(true);
});

test("draft storage excludes secrets and preserves dirty entries at capacity", () => {
  const drafts = new PluginDrafts();
  const config = sampleConfig();
  const fields = {
    limit: { kind: "set", value: "200" },
    secretKey: { kind: "set", value: "private" },
  } as const;
  for (let i = 0; i < 24; i++) expect(drafts.update(String(i), config, "g", fields)).toBe(true);
  expect(drafts.update("extra", config, "g", fields)).toBe(false);
  expect(Object.keys(drafts.get("0")!.fields)).toEqual(["limit"]);
  expect(drafts.get("0")!.base.fields.some((field) => field.name === "secretKey")).toBe(false);
  drafts.discard("1");
  expect(drafts.update("extra", config, "g", fields)).toBe(true);
  expect(drafts.get("0")?.fields.limit).toEqual(fields.limit);
});

test("confirmation requires the same peer, session and generation at submit time", () => {
  const dialog = { target: "net\0a\0sample\0session:one", generation: "g1" };
  expect(confirmationMatches(dialog, dialog.target, "g1")).toBe(true);
  expect(confirmationMatches(dialog, "net\0b\0sample\0session:one", "g1")).toBe(false);
  expect(confirmationMatches(dialog, "net\0a\0sample\0session:two", "g1")).toBe(false);
  expect(confirmationMatches(dialog, dialog.target, "g2")).toBe(false);
});

test("a partial save clears only submitted entries with the same identity", () => {
  const drafts = new PluginDrafts();
  const base = sampleConfig();
  const submitted = {
    limit: { kind: "set", value: "300" },
    mode: { kind: "set", value: "full" },
  } as const;
  drafts.update("a", base, "g1", submitted);
  drafts.update("a", base, "g1", {
    ...submitted,
    mode: { ...submitted.mode },
    note: { kind: "set", value: "more" },
  });
  drafts.acknowledge("a", submitted, { ...base, revision: "r2" }, "g1");
  expect(drafts.get("a")?.fields).toEqual({
    mode: submitted.mode,
    note: { kind: "set", value: "more" },
  });
  expect(drafts.get("a")?.base.revision).toBe("r2");
});

test("table settings follow declared columns, preserve nested IDs and reject lossy edits", () => {
  const parse = (separator: string) =>
    parsePluginSchema(
      enc({
        type: "object",
        "x-ui": { version: 1 },
        properties: {
          routes: {
            type: "string",
            title: "Routes",
            maxLength: 256,
            "x-ui": {
              scopes: ["node"],
              control: "table",
              table: {
                maxRows: 2,
                columns: [{ title: { en: "Route" } }, { title: { en: "Name" }, separator }],
              },
            },
          },
        },
      }),
    );
  expect(parse(",").ok).toBe(false);
  const result = parse("|");
  if (!result.ok) throw new Error(result.reason);
  const table = result.schema.byName.get("routes")?.table;
  if (!table) throw new Error("missing table");
  const rows = [
    ["a", "vendor/model"],
    ["b", "x|y"],
  ];
  expect(tableRows(table, tableValue(table, rows))).toEqual(rows);
  expect(tableRows(table, "a|b,c|d,e|f")).toBe(undefined);
  expect(tableRows(table, "incomplete")).toBe(undefined);
  expect(tableRows(table, "")).toEqual([]);
  const states = new Map([["routes", create(PluginConfigFieldSchema, { localJson: enc("a|b") })]]);
  expect(setDraftField(result.schema, states, {}, "routes", "")).toEqual({
    routes: { kind: "unset" },
  });
});

test("router status follows the active machine's binding and respects external scope", () => {
  const settings: RouterSettings = {
    $typeName: "vandra.app.v1.RouterSettings",
    router: "sample-route",
    nodes: {},
    changedMs: 0n,
    explicitDefault: true,
  };
  expect(routerSelected("sample-route", settings, "a")).toBe(true);
  settings.nodes = { a: "sample-route", b: "other@b" };
  expect(routerSelected("sample-route", settings, "a")).toBe(true);
  expect(routerSelected("sample-route", settings, "b")).toBe(false);
  expect(routerSelected("other", settings, "b")).toBe(false);
  expect(routerSelected("sample-route", settings)).toBe(false);
});
