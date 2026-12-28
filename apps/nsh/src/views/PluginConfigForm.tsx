import type { PluginConfig } from "@vandra/app";
import {
  Accordion,
  AccordionContent,
  AccordionItem,
  AccordionTrigger,
  AgentAppProjectSection,
  Alert,
  AlertDescription,
  Badge,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Switch,
  Text,
} from "agentui/native";
import { cleanup, signal, View, windowSize } from "nsh";
import { type PluginDrafts, sameVersion } from "../client/plugin-drafts.ts";
import { canReviewOperation, operationLocked, type PluginOpRecord } from "../client/plugins.ts";
import { FieldFill } from "./FieldRow.tsx";
import { PluginOperation } from "./PluginOperation.tsx";
import { pt } from "./pluginMessages.ts";
import {
  decodeConfigScalar,
  detectConfigConflicts,
  draftDisplayInput,
  effectiveDraftValue,
  type FieldConflict,
  indexConfigFields,
  isSchemaFieldVisible,
  keepNonConflictingDraft,
  type ParsedPluginSchema,
  type PluginConfigDraft,
  type PluginConfigScalar,
  type PluginFieldError,
  type PluginSchemaField,
  parsePluginSchema,
  type ReferenceCatalog,
  setDraftField,
  unsetDraftField,
  validatePluginDraft,
} from "./pluginSchema.ts";
import { formatTokenCount, sanitizePluginText } from "./pluginText.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export type PluginConfigSaveInput = {
  readonly set: Readonly<Record<string, PluginConfigScalar>>;
  readonly unset: readonly string[];
};

// Match the width at which FieldGroup starts laying out labels beside controls.
const FIELD_COLUMNS_WIDTH = 448;

function formatScalar(value: PluginConfigScalar | undefined, unit: string): string {
  if (value === undefined) return "—";
  if (typeof value === "boolean")
    return value ? pt("plugins.status.enabled") : pt("plugins.status.disabled");
  if (typeof value === "number") {
    const formatted = unit === "tokens" ? formatTokenCount(value) : String(value);
    return unit ? `${formatted} ${unit}` : formatted;
  }
  return sanitizePluginText(value, 128);
}

function formatConflict(item: FieldConflict, scope: "node" | "session", narrow: boolean): string {
  const reset = scope === "session" ? pt("plugins.restore.machine") : pt("plugins.restore.default");
  const edit = item.mineUnset
    ? reset
    : formatScalar(item.mine, "") || pt("plugins.conflict.cleared");
  const server = `${pt("plugins.conflict.server")}: ${formatScalar(item.server, "")}`;
  const mine = `${pt("plugins.conflict.mine")}: ${edit}`;
  return [server, mine].join(narrow ? "\n" : " · ");
}

function errorTextOf(err: PluginFieldError): string {
  switch (err.code) {
    case "required":
      return pt("plugins.error.required");
    case "integer":
      return pt("plugins.error.integer");
    case "range":
      return pt("plugins.error.range", {
        min: err.min ?? 0,
        max: err.max ?? 0,
      });
    case "maxLength":
      return pt("plugins.error.maxLength", { max: err.max });
    case "invalidOption":
      return pt("plugins.error.invalidOption");
    case "plainText":
      return pt("plugins.error.plainText");
    case "secretWriteBlocked":
      return pt("plugins.error.secretWriteBlocked");
    case "providerRequired":
      return pt("plugins.error.providerRequired");
    case "unavailableReference":
      return pt("plugins.error.unavailableReference");
  }
}

export function PluginConfigForm(props: {
  config: PluginConfig;
  drafts: PluginDrafts;
  targetKey: string;
  generation: string;
  scope: "node" | "session";
  disabled?: boolean;
  offline?: boolean;
  needsUpdate?: boolean;
  catalog?: ReferenceCatalog;
  op?: PluginOpRecord;
  saveLabel?: string;
  onSave?: (input: PluginConfigSaveInput) => Promise<void>;
  onStopWaiting?: () => void;
  onCheckOutcome?: () => void;
  onDismissOp?: () => void;
  onReviewed?: () => void;
  onReload?: () => void;
  onOpenUpdates?: () => void;
}) {
  const parsed = () => parsePluginSchema(props.config.schemaJson);
  const key = props.targetKey;
  const drafts = props.drafts;
  const version = signal(0);
  let updates = 0;
  let disposed = false;
  cleanup(() => {
    disposed = true;
  });
  cleanup(drafts.watch(() => version.set(++updates)));
  const edit = () => {
    version();
    return drafts.get(key);
  };
  const full = () => {
    version();
    return drafts.full(key);
  };
  const draft = (): PluginConfigDraft => edit()?.fields ?? {};
  const setDraft = (fields: PluginConfigDraft) => {
    if (!disposed && props.targetKey === key)
      drafts.update(key, props.config, props.generation, fields);
  };
  const narrow = signal(windowSize().width < FIELD_COLUMNS_WIDTH);
  const advancedOpen = signal(false);
  const submitError = signal("");
  const submitted = signal(false);
  const hasConflict = () => {
    const original = edit();
    return (
      props.op?.phase === "conflict" ||
      Boolean(
        original &&
          !operationLocked(props.op) &&
          !sameVersion(original, props.config, props.generation),
      )
    );
  };
  const conflicts = () => {
    const original = edit();
    if (!original) return [];
    const schema = parsePluginSchema(original.base.schemaJson);
    if (!schema.ok) return [];
    return detectConfigConflicts(schema.schema, original.base, props.config, original.fields);
  };
  const resolveConflict = (keep: boolean) => {
    if (disposed || key !== props.targetKey || !hasConflict() || (keep && props.disabled)) return;
    const remaining = keep ? keepNonConflictingDraft(conflicts(), draft()) : {};
    drafts.discard(key);
    if (keep) setDraft(remaining);
    submitted.set(false);
    submitError.set("");
    props.onDismissOp?.();
    if (!keep) props.onReload?.();
  };

  const states = () => indexConfigFields(props.config);
  const validation = () => {
    const res = parsed();
    if (!res.ok) return undefined;
    return validatePluginDraft(res.schema, states(), draft(), props.catalog);
  };

  const opPending = () => props.op?.phase === "pending" || props.op?.phase === "checking";
  const allReadOnly = () => {
    const fields = props.config.fields;
    return fields.length > 0 && fields.every((f) => !f.editable);
  };
  const formLocked = () =>
    Boolean(props.disabled || props.offline || props.needsUpdate || hasConflict() || full());

  const save = async () => {
    if (disposed || key !== props.targetKey) return;
    if (props.op?.hidden) return props.onCheckOutcome?.();
    if (operationLocked(props.op)) return;
    const res = parsed();
    const val = validation();
    if (!res.ok || !val || !props.onSave || formLocked()) return;
    submitted.set(true);
    submitError.set("");
    if (!val.valid) {
      // Automatically reveal advanced fields if any advanced field has an error.
      for (const field of res.schema.fields) {
        if (!val.errors[field.name]) continue;
        const group = res.schema.groups.find((g) => g.id === field.group);
        if (field.advanced || group?.advanced) {
          advancedOpen.set(true);
          break;
        }
      }
      return;
    }
    if (!val.dirty) return;
    try {
      await props.onSave({ set: val.set, unset: val.unset });
    } catch (cause) {
      if (disposed || key !== props.targetKey || props.op) return;
      submitError.set(sanitizePluginText(cause instanceof Error ? cause.message : String(cause)));
    }
  };

  const renderField = (schema: ParsedPluginSchema, field: PluginSchemaField) => {
    const state = () => states().get(field.name);
    const visible = () => isSchemaFieldVisible(schema, states(), draft(), field.name);
    const fieldError = () => {
      const val = validation();
      if (!val) return undefined;
      const err = val.errors[field.name];
      if (!err) return undefined;
      return submitted() || draft()[field.name] !== undefined ? errorTextOf(err) : undefined;
    };
    const fieldDisabled = () => formLocked() || !state()?.editable;
    const change = (value: string | boolean) => {
      if (fieldDisabled()) return;
      setDraft(
        setDraftField(schema, states(), draft(), field.name, value, operationLocked(props.op)),
      );
      submitError.set("");
    };
    const sourceLabel = () => {
      const s = state();
      if (!s || field.secret) return "";
      const entry = draft()[field.name];
      if (entry?.kind === "unset") {
        const targetVal = decodeConfigScalar(s.restoreJson);
        return pt("plugins.restore.preview", { value: formatScalar(targetVal, field.unit) });
      }
      if (s.source === "session") return pt("plugins.source.session");
      if (s.source === "node") {
        return props.scope === "session"
          ? pt("plugins.source.inherited")
          : pt("plugins.source.node");
      }
      if (s.source === "default") return pt("plugins.source.default");
      return "";
    };
    const canRestore = () => {
      if (field.secret || fieldDisabled()) return false;
      const s = state();
      if (!s) return false;
      const hasLocal = decodeConfigScalar(s.localJson) !== undefined;
      const hasRestore = decodeConfigScalar(s.restoreJson) !== undefined;
      if (field.required && !hasRestore) return false;
      return hasLocal && draft()[field.name]?.kind !== "unset";
    };
    const providerChoices = () =>
      (props.catalog?.providers ?? []).map((p) => ({
        value: p.id,
        label: sanitizePluginText(p.id, 64),
      }));
    const modelChoices = () => {
      if (field.control !== "model") return [];
      const pf = schema.byName.get(field.providerField);
      const pv = pf ? effectiveDraftValue(pf, states().get(pf.name), draft()) : undefined;
      if (typeof pv !== "string" || !pv) return [];
      const match = props.catalog?.providers.find((p) => p.id === pv);
      return (match?.models ?? []).map((m) => ({ value: m, label: sanitizePluginText(m, 96) }));
    };

    return (
      <If when={visible()}>
        <Field orientation={narrow() ? "vertical" : "responsive"}>
          <FieldLabel text={field.title} />
          <FieldFill>
            <View class="w-full min-w-0 gap-2">
              <View
                class={
                  narrow()
                    ? "w-full min-w-0 items-start gap-1"
                    : "w-full min-w-0 flex-row items-center justify-between gap-2"
                }
              >
                {field.secret ? (
                  <View class="w-full min-w-0 flex-row items-center gap-2">
                    <Badge variant="outline">
                      {state()?.secretSet ? pt("plugins.secret.set") : pt("plugins.secret.notSet")}
                    </Badge>
                    <Text class="min-w-0 flex-1" size="xs" tone="muted">
                      {pt("plugins.secret.dedicated")}
                    </Text>
                  </View>
                ) : field.type === "boolean" ? (
                  <Switch
                    testID={`plugin-field:${field.name}`}
                    accessibilityLabel={field.title}
                    checked={draftDisplayInput(field, state(), draft()) === true}
                    disabled={fieldDisabled()}
                    onCheckedChange={(event) => {
                      change(event.checked);
                    }}
                  />
                ) : field.enumValues ? (
                  <View class={narrow() ? "w-full min-w-0" : "min-w-0 flex-1"}>
                    <WorkspaceChoice
                      testID={`plugin-field:${field.name}`}
                      field
                      class="w-full"
                      title={field.title}
                      value={String(draftDisplayInput(field, state(), draft())) || null}
                      disabled={fieldDisabled()}
                      items={field.enumValues.map((val) => ({
                        value: val,
                        label: sanitizePluginText(val, 64),
                      }))}
                      onValueChange={(value) => {
                        change(value);
                      }}
                    />
                  </View>
                ) : field.control === "provider" || field.control === "model" ? (
                  <View class={narrow() ? "w-full min-w-0" : "min-w-0 flex-1"}>
                    <If
                      when={
                        (field.control === "provider" ? providerChoices() : modelChoices()).length >
                        0
                      }
                      else={
                        <Input
                          testID={`plugin-field:${field.name}`}
                          accessibilityLabel={field.title}
                          disabled={fieldDisabled()}
                          placeholder={
                            field.control === "provider"
                              ? pt("plugins.field.selectProvider")
                              : pt("plugins.field.selectModel")
                          }
                          value={String(draftDisplayInput(field, state(), draft()))}
                          onValueChange={(event) => {
                            change(event.value);
                          }}
                        />
                      }
                    >
                      <WorkspaceChoice
                        testID={`plugin-field:${field.name}`}
                        field
                        class="w-full"
                        title={
                          field.control === "provider"
                            ? pt("plugins.field.selectProvider")
                            : pt("plugins.field.selectModel")
                        }
                        value={String(draftDisplayInput(field, state(), draft())) || null}
                        disabled={fieldDisabled()}
                        items={field.control === "provider" ? providerChoices() : modelChoices()}
                        onValueChange={(value) => {
                          change(value);
                        }}
                      />
                    </If>
                  </View>
                ) : (
                  <View
                    class={
                      narrow()
                        ? "w-full min-w-0 flex-row items-center gap-2"
                        : "flex-1 min-w-0 flex-row items-center gap-2"
                    }
                  >
                    <Input
                      testID={`plugin-field:${field.name}`}
                      accessibilityLabel={field.title}
                      class={
                        narrow() && field.type === "integer" ? "flex-1 min-w-28" : "flex-1 min-w-0"
                      }
                      disabled={fieldDisabled()}
                      value={String(draftDisplayInput(field, state(), draft()))}
                      onValueChange={(event) => {
                        change(event.value);
                      }}
                    />
                    <If when={field.unit}>
                      <Text class="min-w-0 shrink" size="sm" tone="muted">
                        {field.unit}
                      </Text>
                    </If>
                  </View>
                )}
                <If when={canRestore()}>
                  <Button
                    testID={`plugin-restore:${field.name}`}
                    class={narrow() ? "self-start justify-start px-0" : undefined}
                    variant="ghost"
                    size="sm"
                    onPress={() => {
                      setDraft(unsetDraftField(schema, states(), draft(), field.name));
                      submitError.set("");
                    }}
                  >
                    {props.scope === "session"
                      ? pt("plugins.restore.machine")
                      : pt("plugins.restore.default")}
                  </Button>
                </If>
              </View>
              <If when={sourceLabel()}>
                <Text size="xs" tone="muted">
                  {sourceLabel()}
                </Text>
              </If>
              <If when={field.description}>
                <FieldDescription>{field.description}</FieldDescription>
              </If>
              <If when={!field.secret && !state()?.editable && state()?.reason}>
                <FieldDescription>{sanitizePluginText(state()?.reason, 200)}</FieldDescription>
              </If>
              <If when={fieldError()}>
                <FieldError>{fieldError()!}</FieldError>
              </If>
            </View>
          </FieldFill>
        </Field>
      </If>
    );
  };

  return (
    <View
      class="gap-4"
      onLayout={({ bounds }) => narrow.set(bounds.size.width < FIELD_COLUMNS_WIDTH)}
    >
      <If when={props.needsUpdate}>
        <Alert variant="warning">
          <AlertDescription>{pt("plugins.needsUpdate.config")}</AlertDescription>
        </Alert>
        <If when={props.onOpenUpdates}>
          <Button variant="outline" class="self-start" onPress={props.onOpenUpdates}>
            {pt("plugins.needsUpdate.action")}
          </Button>
        </If>
      </If>

      <If when={!props.needsUpdate && allReadOnly()}>
        <Alert>
          <AlertDescription>
            {sanitizePluginText(props.config.fields[0]?.reason, 200) ||
              pt("plugins.readOnly.banner")}
          </AlertDescription>
        </Alert>
      </If>

      <PluginOperation
        op={props.op}
        onRead={props.onReload}
        onCheck={props.onCheckOutcome}
        onDismiss={props.onDismissOp}
        onReviewed={props.onReviewed}
      />
      <If when={full()}>
        <Alert variant="warning">
          <AlertDescription>{pt("plugins.draftLimit")}</AlertDescription>
        </Alert>
      </If>
      <If when={hasConflict()}>
        <Alert variant="warning">
          <AlertDescription>
            {`${pt("plugins.conflict.title")}: ${pt("plugins.conflict.body")}`}
          </AlertDescription>
        </Alert>
      </If>
      <If when={hasConflict() || (canReviewOperation(props.op) && conflicts().length > 0)}>
        <View class="gap-2 rounded-lg border border-border bg-muted p-3">
          <Each of={conflicts()} key={(item) => item.name}>
            {(item) => (
              <View class="gap-1">
                <Text size="sm" weight="medium">
                  {item().title}
                </Text>
                <Text size="xs" tone="muted">
                  {formatConflict(item(), props.scope, narrow())}
                </Text>
              </View>
            )}
          </Each>
          <If when={hasConflict()}>
            <View class="flex-row flex-wrap gap-2 pt-1">
              <If when={conflicts().length > 0}>
                <Button
                  testID="plugin-conflict-keep"
                  disabled={props.disabled}
                  variant="outline"
                  size="sm"
                  onPress={() => resolveConflict(true)}
                >
                  {pt("plugins.conflict.keepNonConflicting")}
                </Button>
              </If>
              <Button
                testID="plugin-conflict-reload"
                variant="ghost"
                size="sm"
                onPress={() => resolveConflict(false)}
              >
                {pt("plugins.conflict.reload")}
              </Button>
            </View>
          </If>
        </View>
      </If>

      <If
        when={parsed().ok}
        else={
          <Alert variant="warning">
            <AlertDescription>{pt("plugins.unsupportedSchema")}</AlertDescription>
          </Alert>
        }
      >
        <Each
          of={(() => {
            const res = parsed();
            return res.ok ? [res.schema] : [];
          })()}
          key={() => props.config.schemaRevision}
        >
          {(entry) => {
            const schema = entry();
            const groupMap = new Map(schema.groups.map((g) => [g.id, g]));
            const isAdvancedField = (f: PluginSchemaField) =>
              f.advanced || Boolean(groupMap.get(f.group)?.advanced);
            const ungroupedBasic = schema.fields.filter((f) => !f.group && !isAdvancedField(f));
            const basicGroups = schema.groups.filter((g) => !g.advanced);
            const advancedFields = schema.fields.filter((f) => isAdvancedField(f));
            return (
              <View class="gap-4">
                <If when={ungroupedBasic.length > 0}>
                  <FieldGroup>
                    <Each of={ungroupedBasic} key={(f) => f.name}>
                      {(field) => renderField(schema, field())}
                    </Each>
                  </FieldGroup>
                </If>

                <Each of={basicGroups} key={(g) => g.id}>
                  {(group) => {
                    const groupFields = () =>
                      schema.fields.filter((f) => f.group === group().id && !f.advanced);
                    return (
                      <If when={groupFields().length > 0}>
                        <AgentAppProjectSection title={group().title}>
                          <FieldGroup>
                            <Each of={groupFields()} key={(f) => f.name}>
                              {(field) => renderField(schema, field())}
                            </Each>
                          </FieldGroup>
                        </AgentAppProjectSection>
                      </If>
                    );
                  }}
                </Each>

                <If when={advancedFields.length > 0}>
                  <Accordion
                    value={advancedOpen() ? ["advanced"] : []}
                    onValueChange={({ value }) => advancedOpen.set(value.includes("advanced"))}
                  >
                    <AccordionItem value="advanced">
                      <AccordionTrigger
                        testID="plugin-advanced"
                        class={narrow() ? undefined : "py-0"}
                      >
                        {pt("plugins.section.advanced")}
                      </AccordionTrigger>
                      <AccordionContent>
                        <FieldGroup>
                          <Each of={advancedFields} key={(f) => f.name}>
                            {(field) => renderField(schema, field())}
                          </Each>
                        </FieldGroup>
                      </AccordionContent>
                    </AccordionItem>
                  </Accordion>
                </If>

                <If when={submitError()}>
                  <FieldError>{submitError()}</FieldError>
                </If>

                <If when={!allReadOnly() && !props.needsUpdate}>
                  <View class="flex-row flex-wrap items-center gap-2">
                    <Button
                      testID="plugin-save"
                      disabled={
                        formLocked() ||
                        (!props.op?.hidden && (operationLocked(props.op) || !validation()?.dirty))
                      }
                      onPress={() => void save()}
                    >
                      {props.op?.hidden
                        ? pt("plugins.checkOutcome")
                        : opPending()
                          ? pt("plugins.saving")
                          : (props.saveLabel ?? pt("plugins.save"))}
                    </Button>
                    <If when={props.op?.phase === "pending" && props.onStopWaiting}>
                      <Button
                        testID="plugin-stop-waiting"
                        variant="outline"
                        onPress={props.onStopWaiting}
                      >
                        {pt("plugins.stopWaiting")}
                      </Button>
                    </If>
                    <If when={!operationLocked(props.op) && !hasConflict() && !!edit()}>
                      <Button
                        testID="plugin-discard"
                        variant="ghost"
                        onPress={() => {
                          setDraft({});
                          submitted.set(false);
                          submitError.set("");
                        }}
                      >
                        {pt("plugins.discard")}
                      </Button>
                    </If>
                  </View>
                </If>
              </View>
            );
          }}
        </Each>
      </If>
    </View>
  );
}
