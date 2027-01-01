import { Uncertain } from "@openvandra/keywire/state";
import {
  type Agent,
  AgentState,
  type AppCommands,
  BaseMode,
  type Provider,
  type ProviderCatalog,
  ProviderKind,
  type ProviderModelList,
  type ProviderResolution,
  type ProviderSignInFollow,
  type ProviderTarget,
} from "@vandra/app";
import {
  AgentAppPage,
  AgentAppProjectSection,
  Alert,
  AlertDescription,
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  Button,
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  Input,
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMeta,
  ItemTitle,
  Switch,
  Text,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import type { WriteRecovery } from "../client/write-recovery.ts";
import { currentLanguage } from "../language.ts";
import { accountLimits, type PlanLimits } from "../shared/planLimits.ts";
import { type Chosen, chosenFor } from "../shared/providerModels.ts";
import {
  agentNames,
  agentsOf,
  providerAddress,
  spokenDialects,
  usersOf,
} from "../shared/providers.ts";
import {
  choicesOf,
  dialectsOf,
  draftOf,
  fromCatalogTarget,
  offeredDialects,
  type TargetDraft,
  targetOf,
} from "../shared/providerTarget.ts";
import { agentDisplayName } from "../shared/vendor.ts";
import { AgentMark } from "./AgentMark.tsx";
import { FieldFill } from "./FieldRow.tsx";
import { sharedText, t } from "./messages.ts";
import { PlanLimitsHeader } from "./PlanLimits.tsx";
import { ProviderCatalogFields } from "./ProviderCatalogFields.tsx";
import { ProviderModels } from "./ProviderModels.tsx";
import { ProviderSignIn } from "./ProviderSignIn.tsx";
import { ProviderMark } from "./VendorMark.tsx";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";
import { WriteRecoveryPanel } from "./WriteRecovery.tsx";

export function providerInputsValid(name: string, secret: string, draft: TargetDraft): boolean {
  const values =
    draft.kind === "manual"
      ? [draft.baseUrl]
      : [...Object.values(draft.endpoints), ...Object.values(draft.variables)];
  return (
    name.length <= 4096 && secret.length <= 4096 && values.every((value) => value.length <= 4096)
  );
}
type Save = Parameters<AppCommands["saveProvider"]>[0];
type ModelAsk = {
  id: string;
  target: ProviderTarget;
  dialects: string[];
  secret: string;
  noKey: boolean;
};
export type ProviderCommand = {
  operation: "save" | "delete";
  phase: "pending" | "uncertain" | "accepted" | "rejected";
  error?: string;
  recovery?: WriteRecovery;
};

/** The parent keys this form by provider identity and revision. */
export function ProviderEditor(props: {
  provider?: Provider;
  id: string;
  nodeName: string;
  kind?: ProviderKind;
  agent?: string;
  onSignIn?: (id: string) => Promise<ProviderSignInFollow>;
  catalogId?: string;
  agents: Agent[];
  limits?: PlanLimits;
  available?: boolean;
  commands?: ReadonlyMap<string, ProviderCommand>;
  commandActions?: ReadonlyMap<string, ReadonlyMap<"save" | "delete", ProviderCommand>>;
  onCheckCommand?: (id: string, operation?: "save" | "delete") => Promise<void>;
  onDismissCommand?: (id: string, operation?: "save" | "delete") => void;
  onSave: (input: Save) => Promise<void>;
  onDelete?: (id: string, expected: Pick<Provider, "updatedMs" | "keyVersion">) => Promise<void>;
  onListModels: (ask: ModelAsk) => Promise<ProviderModelList>;
  onCatalog: (dialects: string[]) => Promise<ProviderCatalog>;
  onResolve: (target: ProviderTarget, dialects: string[]) => Promise<ProviderResolution>;
}) {
  const id = props.id;
  const kind = props.provider?.kind ?? props.kind ?? ProviderKind.ENDPOINT;
  const account = kind === ProviderKind.AGENT_ACCOUNT;
  const owner = props.provider?.agent ?? props.agent;
  const supported = () => props.agents.some((agent) => agent.id === owner && agent.agentAccounts);
  const usage = () =>
    props.limits && props.provider ? accountLimits(props.limits, props.provider) : undefined;
  const models = () => props.provider?.accountModels.filter((model) => model.id !== "") ?? [];
  const signingIn = signal(false);
  const name = signal(props.provider?.name ?? "");
  const target = signal<TargetDraft>(draftOf(props.provider, props.catalogId));
  const secret = signal("");
  let secretVersion = 0;
  const noKey = signal(props.provider?.noKey ?? false);
  const local = signal(props.provider?.local ?? false);
  const chosen = signal<Chosen>(
    Object.fromEntries(
      Object.entries(props.provider?.models ?? {}).map(([d, models]) => [d, models.ids]),
    ),
  );
  const listed = signal(
    Object.fromEntries(
      Object.entries(props.provider?.listed ?? {}).map(([d, models]) => [d, models.ids]),
    ),
  );
  const catalogs = signal<ProviderCatalog | undefined>();
  const resolution = signal<ProviderResolution | undefined>();
  const errors = signal<Record<string, string>>({});
  const saving = signal(false);
  const deletingPending = signal(false);
  const fetchingModels = signal(false);
  const checking = signal(false);
  const deleting = signal(false);
  const deleted = signal(false);
  const error = signal("");
  let generation = 0;
  let disposed = false;
  let resolving = false;
  cleanup(() => {
    disposed = true;
    generation++;
    secret.set("");
  });
  const command = () => props.commands?.get(id);
  const actionCommand = (op: "save" | "delete") => {
    const byOp = props.commandActions?.get(id)?.get(op);
    if (byOp) return byOp;
    const collapsed = command();
    return collapsed?.operation === op ? collapsed : undefined;
  };
  const recovery = () => actionCommand("save")?.recovery ?? actionCommand("delete")?.recovery;
  const recovered = (action: string) => {
    if (disposed || action !== `provider:delete:${id}`) return;
    deleting.set(false);
    deleted.set(true);
  };
  const wasDeleted = () =>
    deleted() || (!props.provider && actionCommand("delete")?.phase === "accepted");
  const commandBlocked = () =>
    wasDeleted() ||
    props.available === false ||
    saving() ||
    deletingPending() ||
    ["pending", "uncertain"].includes(actionCommand("save")?.phase ?? "") ||
    ["pending", "uncertain"].includes(actionCommand("delete")?.phase ?? "");
  const writeBlocked = () => commandBlocked() || signingIn();
  const saveBlocked = () =>
    writeBlocked() ||
    (account && (!supported() || (!props.provider && actionCommand("save")?.phase === "accepted")));
  const validInputs = () => providerInputsValid(name(), secret(), target());
  const wanted = () => spokenDialects(props.agents);
  const catalog = () =>
    target().kind === "catalog"
      ? catalogs()?.providers.find(
          (p) => p.id === (target() as Extract<TargetDraft, { kind: "catalog" }>).provider,
        )
      : undefined;
  const dialects = () => dialectsOf(target(), catalog(), wanted());
  const keyless = () => kind === ProviderKind.ENDPOINT && target().kind === "manual" && noKey();
  const needsSecret = () =>
    !account &&
    !keyless() &&
    (!props.provider || props.provider.noKey || props.provider.local !== local());
  const resolveLatest = async () => {
    if (resolving) return;
    resolving = true;
    let current: number;
    do {
      current = generation;
      const draft = target();
      const served = dialects();
      if (
        kind !== ProviderKind.ENDPOINT ||
        !validInputs() ||
        !served.length ||
        (draft.kind === "manual" && !draft.baseUrl.trim())
      )
        break;
      try {
        const value = await props.onResolve(targetOf(draft), served);
        if (!disposed && current === generation) resolution.set(value);
      } catch (cause) {
        if (!disposed && current === generation) error.set(String(cause));
      }
    } while (!disposed && current !== generation);
    resolving = false;
  };
  const refresh = () => {
    generation++;
    resolution.set(undefined);
    void resolveLatest();
  };
  const setTarget = (value: TargetDraft) => {
    target.set(
      value.kind === "manual"
        ? { ...value, baseUrl: value.baseUrl.slice(0, 4097) }
        : {
            ...value,
            variables: Object.fromEntries(
              Object.entries(value.variables).map(([key, field]) => [key, field.slice(0, 4097)]),
            ),
          },
    );
    error.set("");
    refresh();
  };
  if (!account)
    void props
      .onCatalog(wanted())
      .then((value) => {
        if (!disposed) {
          catalogs.set(value);
          refresh();
        }
      })
      .catch((cause) => {
        if (!disposed) error.set(String(cause));
      });
  const runSlot = async (
    slot: ReturnType<typeof signal<boolean>>,
    guard: () => boolean,
    action: () => Promise<void>,
    success: () => void = () => {},
  ) => {
    if (guard()) return;
    slot.set(true);
    error.set("");
    const version = secretVersion;
    let clearSecret = slot === saving;
    try {
      await action();
      if (!disposed) success();
    } catch (cause) {
      if (disposed) return;
      if (
        slot !== fetchingModels &&
        (cause instanceof Uncertain || command()?.phase === "uncertain")
      )
        return;
      clearSecret = false;
      error.set(cause instanceof Error ? cause.message : String(cause));
    } finally {
      if (!disposed) {
        // Only the command tracker needs the submitted credential for a retry.
        if (clearSecret && secretVersion === version) secret.set("");
        slot.set(false);
      }
    }
  };
  const save = () => {
    const value = target();
    const withoutKey = keyless();
    if (
      !validInputs() ||
      !name().trim() ||
      (kind === ProviderKind.ENDPOINT && (!resolution() || resolution()!.problems.length))
    )
      return;
    if (needsSecret() && !secret().trim()) return;
    void runSlot(saving, saveBlocked, () =>
      props.onSave({
        id,
        name: name().trim(),
        kind,
        ...(kind === ProviderKind.ENDPOINT ? { target: targetOf(value) } : {}),
        dialects: kind === ProviderKind.ENDPOINT ? dialects() : [],
        secret: withoutKey ? "" : secret().trim(),
        models: kind === ProviderKind.ENDPOINT ? chosenFor(chosen(), dialects()) : {},
        ...(account ? { agent: owner } : {}),
        local: account || local(),
        noKey: withoutKey,
      }),
    );
  };
  const fetch = () => {
    if (!validInputs()) return;
    void runSlot(
      fetchingModels,
      () => props.available === false || fetchingModels(),
      async () => {
        const keyless = target().kind === "manual" && noKey();
        const response = await props.onListModels({
          id,
          target: targetOf(target()),
          dialects: dialects(),
          secret: keyless ? "" : secret().trim(),
          noKey: keyless,
        });
        if (!disposed) {
          listed.set(
            Object.fromEntries(
              Object.entries(response.listed).map(([d, models]) => [d, models.ids]),
            ),
          );
          errors.set(response.errors);
        }
      },
    );
  };
  return (
    <AgentAppPage>
      <If when={wasDeleted()}>
        <Text>{currentLanguage() === "zh-Hans" ? "服务商已删除。" : "Provider deleted."}</Text>
      </If>
      <If
        when={account}
        else={
          <View class="flex-row items-center gap-3">
            <ProviderMark
              id={
                kind === ProviderKind.ACCOUNT
                  ? "claude"
                  : target().kind === "catalog"
                    ? (target() as Extract<TargetDraft, { kind: "catalog" }>).provider
                    : undefined
              }
              class="size-5 tint-foreground shrink-0"
            />
            <View class="min-w-0">
              <Text size="base">
                {props.provider?.name || sharedText("providers.endpointName")}
              </Text>
              <Text size="xs" tone="muted">
                {[
                  props.provider?.local
                    ? sharedText("providers.onlyOn").replace("{node}", props.nodeName)
                    : sharedText("providers.everywhere"),
                  agentNames(usersOf({ kind, dialects: dialects() }, props.agents)) ||
                    sharedText("providers.unused"),
                  providerAddress({ kind, target: targetOf(target()) }),
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </Text>
            </View>
          </View>
        }
      >
        <View class="flex-row items-center gap-3">
          <AgentMark id={owner ?? ""} class="size-5 tint-foreground shrink-0" />
          <View class="min-w-0">
            <Text size="base">
              {props.provider?.name ||
                sharedText("providers.agentAccountName").replace(
                  "{agent}",
                  (() => {
                    const matched = owner ? props.agents.find((a) => a.id === owner) : undefined;
                    return matched
                      ? agentDisplayName(matched)
                      : owner
                        ? agentDisplayName(owner)
                        : "";
                  })(),
                )}
            </Text>
            <Text size="xs" tone="muted">
              {[
                sharedText("providers.onlyOn").replace("{node}", props.nodeName),
                (() => {
                  const matched = owner ? props.agents.find((a) => a.id === owner) : undefined;
                  return matched ? agentDisplayName(matched) : owner ? agentDisplayName(owner) : "";
                })(),
                props.provider && providerAddress(props.provider),
              ]
                .filter(Boolean)
                .join(" · ")}
            </Text>
          </View>
        </View>
        <Text size="sm" tone="muted">
          {sharedText("providers.agentAccountLocalHint")}
        </Text>
        <If when={props.provider && props.onSignIn && !wasDeleted()}>
          <ProviderSignIn
            open={() => props.onSignIn!(id)}
            disabled={commandBlocked() || !supported() || deleting()}
            signedIn={props.provider?.state === AgentState.READY}
            onBusy={signingIn.set}
          />
        </If>
      </If>
      <If when={!validInputs()}>
        <FieldError>{t("providers.inputLong")}</FieldError>
      </If>
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel text={sharedText("providers.name")} />
          <Input
            testID="provider-name"
            value={name()}
            onValueChange={(e) => {
              const before = validInputs();
              name.set(e.value.slice(0, 4097));
              if (!before && validInputs()) refresh();
            }}
          />
        </Field>
        <If when={kind === ProviderKind.ENDPOINT}>
          <If when={target().kind === "manual"}>
            <Field orientation="responsive">
              <FieldLabel text={sharedText("providers.baseUrl")} />
              <Input
                testID="provider-url"
                value={
                  target().kind === "manual"
                    ? (target() as Extract<TargetDraft, { kind: "manual" }>).baseUrl
                    : ""
                }
                placeholder="https://relay.example.com/v1"
                onValueChange={(e) => {
                  const current = target();
                  if (current.kind === "manual") setTarget({ ...current, baseUrl: e.value });
                }}
              />
            </Field>
            <Field orientation="responsive">
              <FieldLabel text={sharedText("providers.mode")} />
              <FieldFill>
                <WorkspaceChoice
                  field
                  class="w-full"
                  title={sharedText("providers.mode")}
                  value={String(
                    target().kind === "manual"
                      ? (target() as Extract<TargetDraft, { kind: "manual" }>).mode
                      : BaseMode.CHECKED,
                  )}
                  items={[
                    {
                      value: String(BaseMode.CHECKED),
                      label: sharedText("providers.mode.checked"),
                    },
                    { value: String(BaseMode.ROOT), label: sharedText("providers.mode.root") },
                    {
                      value: String(BaseMode.CORRECTED),
                      label: sharedText("providers.mode.corrected"),
                    },
                    { value: String(BaseMode.EXACT), label: sharedText("providers.mode.exact") },
                  ]}
                  onValueChange={(value) => {
                    const current = target();
                    if (current.kind === "manual")
                      setTarget({ ...current, mode: Number(value) as BaseMode });
                  }}
                />
              </FieldFill>
            </Field>
          </If>
          <If when={target().kind === "catalog"}>
            <ProviderCatalogFields
              draft={target() as Extract<TargetDraft, { kind: "catalog" }>}
              catalog={catalog()}
              resolution={resolution()}
              onChange={setTarget}
            />
          </If>
          <Each
            of={choicesOf(resolution()?.problems ?? []).filter(
              (choice) => choice.kind === "catalog",
            )}
          >
            {(choice) => (
              <Button
                variant="outline"
                onPress={() => {
                  const selected = choice();
                  if (selected.kind === "catalog") setTarget(fromCatalogTarget(selected.target));
                }}
              >
                {sharedText("providers.official")}
              </Button>
            )}
          </Each>
          <If when={offeredDialects(target(), catalog(), wanted()).length > 0}>
            <Field orientation="responsive">
              <FieldLabel text={sharedText("providers.dialects")} />
              <ItemGroup class="w-full min-w-0 col-start-5 col-span-8">
                <Each of={offeredDialects(target(), catalog(), wanted())}>
                  {(d) => (
                    <Item size="compact">
                      <ItemContent>
                        <ItemTitle
                          text={
                            agentNames(agentsOf(d(), props.agents)) ||
                            sharedText("providers.unused")
                          }
                        />
                        <If
                          when={
                            resolution()?.dialects.find((item) => item.dialect === d())?.baseUrl
                          }
                        >
                          <ItemDescription>
                            <Text mono tone="muted">
                              {resolution()?.dialects.find((item) => item.dialect === d())?.baseUrl}
                            </Text>
                          </ItemDescription>
                        </If>
                      </ItemContent>
                      <ItemMeta>
                        <Text mono tone="muted" size="xs">
                          {d()}
                        </Text>
                      </ItemMeta>
                      <Switch
                        accessibilityLabel={d()}
                        checked={dialects().includes(d())}
                        onCheckedChange={(e) => {
                          const current = target();
                          const selected = dialects();
                          setTarget({
                            ...current,
                            dialects: e.checked
                              ? [...selected, d()]
                              : selected.filter((v) => v !== d()),
                          });
                        }}
                      />
                    </Item>
                  )}
                </Each>
              </ItemGroup>
            </Field>
          </If>
          <If when={target().kind === "manual"}>
            <Field orientation="responsive">
              <FieldLabel text={sharedText("providers.noKey")} />
              <Switch
                accessibilityLabel={sharedText("providers.noKey")}
                checked={noKey()}
                onCheckedChange={(e) => noKey.set(e.checked)}
              />
            </Field>
          </If>
          <Each
            of={choicesOf(resolution()?.problems ?? []).flatMap((choice) =>
              choice.kind === "message" ? [choice.text] : [],
            )}
          >
            {(message) => <FieldError>{message()}</FieldError>}
          </Each>
        </If>
        <If when={!account}>
          <If when={!keyless()}>
            <Field orientation="responsive">
              <FieldLabel
                text={sharedText(
                  kind === ProviderKind.ENDPOINT ? "providers.key" : "providers.token",
                )}
              />
              <Input
                type="password"
                testID="provider-secret"
                value={secret()}
                onValueChange={(e) => {
                  const before = validInputs();
                  secretVersion++;
                  secret.set(e.value.slice(0, 4097));
                  if (!before && validInputs()) refresh();
                }}
              />
              <If when={props.provider}>
                <FieldDescription>
                  {props.provider?.keyHint
                    ? sharedText("providers.keepSecret").replace("{hint}", props.provider.keyHint)
                    : sharedText("providers.keepSecretPlain")}
                </FieldDescription>
              </If>
            </Field>
          </If>
          <Field orientation="responsive">
            <FieldLabel text={sharedText("providers.keptOn")} />
            <FieldFill>
              <WorkspaceChoice
                field
                class="w-full"
                title={sharedText("providers.keptOn")}
                value={local() ? "local" : "all"}
                items={[
                  { value: "all", label: sharedText("providers.everywhere") },
                  {
                    value: "local",
                    label: sharedText("providers.onlyOn").replace("{node}", props.nodeName),
                  },
                ]}
                onValueChange={(value) => local.set(value === "local")}
              />
            </FieldFill>
          </Field>
        </If>
        <If when={error()}>
          <FieldError>{error()}</FieldError>
        </If>
        <WriteRecoveryPanel
          actions={!deleting() && recovery() ? [recovery()!] : []}
          connected={props.available !== false}
          onSuccess={recovered}
        />
        <If when={command()?.phase === "uncertain" && !deleting()}>
          <If when={!recovery()}>
            <FieldError>{t("devices.uncertain")}</FieldError>
          </If>
          <View class="flex-row gap-2">
            <If when={props.onCheckCommand && !recovery()}>
              <Button
                variant="outline"
                disabled={checking()}
                onPress={() => {
                  if (props.onCheckCommand) {
                    checking.set(true);
                    void props
                      .onCheckCommand(id)
                      .then(() => {
                        if (!disposed && command()?.phase !== "uncertain") error.set("");
                      })
                      .catch((cause) => {
                        if (!disposed) error.set(String(cause));
                      })
                      .finally(() => {
                        if (!disposed) checking.set(false);
                      });
                  }
                }}
              >
                {t("devices.checkAgain")}
              </Button>
            </If>
            <If when={props.onDismissCommand && command()?.error}>
              <Button
                variant="ghost"
                onPress={() => {
                  props.onDismissCommand?.(id);
                  error.set("");
                }}
              >
                {t("devices.dismiss")}
              </Button>
            </If>
          </View>
        </If>
      </FieldGroup>
      <If when={kind === ProviderKind.ENDPOINT}>
        <ProviderModels
          dialects={dialects()}
          agents={props.agents}
          listed={listed()}
          chosen={chosen()}
          errors={errors()}
          loading={fetchingModels()}
          onFetch={
            props.available !== false &&
            !fetchingModels() &&
            validInputs() &&
            resolution() &&
            !resolution()!.problems.length
              ? fetch
              : undefined
          }
          onChange={chosen.set}
        />
      </If>
      <View class="flex-row gap-2">
        <Button
          testID="provider-save"
          disabled={
            saveBlocked() ||
            !validInputs() ||
            !name().trim() ||
            (needsSecret() && !secret().trim()) ||
            (kind === ProviderKind.ENDPOINT && (!resolution() || !!resolution()!.problems.length))
          }
          onPress={save}
        >
          {sharedText("providers.save")}
        </Button>
        <If when={props.provider && props.onDelete}>
          <Button
            testID="provider-delete"
            variant="destructive"
            disabled={writeBlocked()}
            onPress={() => deleting.set(true)}
          >
            {sharedText("providers.delete")}
          </Button>
        </If>
      </View>
      <If when={account && props.provider && !wasDeleted()}>
        <If when={props.provider?.state === AgentState.SIGNED_OUT}>
          <Alert variant="warning">
            <AlertDescription>{t("account.signedOutHint")}</AlertDescription>
          </Alert>
        </If>
        <If when={props.provider?.state !== AgentState.SIGNED_OUT && usage()?.windows.length}>
          <AgentAppProjectSection title={sharedText("providers.usage")}>
            <PlanLimitsHeader row={usage()!} variant="default" bordered={false} />
          </AgentAppProjectSection>
        </If>
        <AgentAppProjectSection title={t("account.models")}>
          <If
            when={models().length > 0}
            else={
              <Text size="sm" tone="muted">
                {t("account.noModels")}
              </Text>
            }
          >
            <ItemGroup>
              <Each of={models()} key={(model) => model.id}>
                {(model) => (
                  <Item size="compact">
                    <ItemContent>
                      <ItemTitle text={model().name || model().id} />
                      <If when={model().description}>
                        <ItemDescription>{model().description}</ItemDescription>
                      </If>
                    </ItemContent>
                    <If when={model().price}>
                      <ItemMeta>
                        <Text size="xs" tone="muted">
                          {model().price}
                        </Text>
                      </ItemMeta>
                    </If>
                  </Item>
                )}
              </Each>
            </ItemGroup>
          </If>
        </AgentAppProjectSection>
      </If>
      <AlertDialog
        open={deleting()}
        onOpenChange={(e) => {
          // Escape / dismiss always cancels; never confirms delete.
          deleting.set(e.open);
        }}
      >
        <AlertDialogHeader>
          <AlertDialogTitle
            text={sharedText("providers.deleteTitle").replace("{name}", props.provider?.name ?? "")}
          />
          <AlertDialogDescription
            text={sharedText(account ? "providers.deleteAgentAccount" : "providers.deleteHint")}
          />
        </AlertDialogHeader>
        <If when={error()}>
          <FieldError>{error()}</FieldError>
        </If>
        <WriteRecoveryPanel
          actions={deleting() && recovery() ? [recovery()!] : []}
          connected={props.available !== false}
          onSuccess={recovered}
        />
        <If when={deleting() && recovery() && command()?.error && props.onDismissCommand}>
          <Button variant="ghost" onPress={() => props.onDismissCommand?.(id, "delete")}>
            {t("devices.dismiss")}
          </Button>
        </If>
        <AlertDialogFooter>
          <View class="flex-row gap-2">
            <Button
              testID="provider-cancel-delete"
              variant="outline"
              onPress={() => deleting.set(false)}
            >
              {sharedText("dialog.cancel")}
            </Button>
            <Button
              testID="provider-confirm-delete"
              variant="destructive"
              disabled={writeBlocked() || !props.onDelete}
              onPress={() => {
                const provider = props.provider;
                if (provider && props.onDelete)
                  void runSlot(
                    deletingPending,
                    writeBlocked,
                    () => props.onDelete!(id, provider),
                    () => deleting.set(false),
                  );
              }}
            >
              {sharedText("providers.delete")}
            </Button>
          </View>
        </AlertDialogFooter>
      </AlertDialog>
    </AgentAppPage>
  );
}
