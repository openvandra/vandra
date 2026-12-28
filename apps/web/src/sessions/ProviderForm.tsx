import { equals } from "@bufbuild/protobuf";
import { ApiIcon, LinkSquare02Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  type Agent,
  AgentState,
  type AppCommands,
  type CatalogProvider,
  newId,
  type Provider,
  ProviderKind,
  type ProviderLimits,
  ProviderModelMode,
  type ProviderResolution,
  ProviderTargetSchema,
  resolveProvider,
} from "@vandra/app";
import { type FormEvent, useEffect, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Masked, MaskedText, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { PrivateError } from "../shared/PrivateError.tsx";
import { markModelsSeen } from "./modelOrder.ts";
import { PlanLimitsList } from "./PlanLimits.tsx";
import { ProviderModels } from "./ProviderModels.tsx";
import { ProviderTargetFields } from "./ProviderTargetFields.tsx";
import type { ProviderPreset } from "./providerCatalog.ts";
import {
  agentAccountMachines,
  everywhere,
  type Failure,
  fetchVia,
  type Home,
  type HomeNode,
  resolveAgentAccountHome,
  saveAs,
  savePlan,
} from "./providerHome.ts";
import { type Chosen, chosenFor } from "./providerModels.ts";
import {
  agentNames,
  providerAccountLink,
  providerAddress,
  providerLabel,
  providerReach,
  spokenDialects,
  usersOf,
} from "./providers.ts";
import { dialectsOf, draftOf, loopbackHost, type TargetDraft, targetOf } from "./providerTarget.ts";
import { navigate, type Route, routeHref } from "./route.ts";
import { useProviderSignIn } from "./useProviderSignIn.ts";

// ProviderMachine is a machine of the Network a provider can be kept on,
// with its Node's client and commands, which save it there.
export type ProviderMachine = HomeNode & {
  os?: string;
  agents?: Agent[];
  client: Remote;
  commands: AppCommands;
};

// allMachines is the choice of keeping a provider on every machine.
// Node keys are hex, never this.
const allMachines = "all";

// resolveAfter is how long a target rests before the Node resolves it.
const resolveAfter = 300;

export function ProviderForm({
  client,
  agents,
  provider,
  preset,
  catalogs,
  machines,
  selected,
  home,
  route,
  usage,
  page = false,
}: {
  client: Remote;
  agents: Agent[];
  provider: Provider | undefined;
  preset: ProviderPreset | undefined;
  // catalogs are the catalogued providers offered, to set one up from a
  // URL typed as a relay's.
  catalogs: CatalogProvider[];
  // machines are the Network's; selected is the one the page is viewed on,
  // and home where the provider is kept now.
  machines: ProviderMachine[];
  selected: string;
  home: Home;
  route: Extract<Route, { kind: "providers" }>;
  // usage is what was seen of an account's plan.
  usage?: ProviderLimits | undefined;
  // page is set where the form is the whole page, its name the page's heading.
  page?: boolean;
}) {
  const Heading = page ? "h1" : "h2";
  const masked = useMasking();
  const [id] = useState(() => provider?.id ?? newId());
  const [destinationId] = useState(newId);
  const kind = provider?.kind ?? preset?.kind ?? ProviderKind.ENDPOINT;
  const endpoint = kind === ProviderKind.ENDPOINT;
  const agentAccount = kind === ProviderKind.AGENT_ACCOUNT;
  const agentId = provider?.agent ?? preset?.agent ?? "";
  const [name, setName] = useState(provider?.name ?? preset?.name ?? "");
  const [draft, setDraft] = useState<TargetDraft>(() => draftOf(provider, preset?.catalog?.id));
  const [secret, setSecret] = useState("");
  const [noKey, setNoKey] = useState(provider?.noKey ?? false);
  const eligibleMachines = agentAccount ? agentAccountMachines(machines, agentId) : [];
  const canPickMachine = agentAccount && !provider && eligibleMachines.length > 1;
  const [pickedNode, setPickedNode] = useState<string | undefined>(undefined);
  const resolvedHome =
    agentAccount && !provider
      ? resolveAgentAccountHome(
          eligibleMachines,
          pickedNode ? { node: pickedNode } : undefined,
          selected,
        )
      : undefined;
  const existingLocalHome: Home = "node" in home ? home : { node: selected };
  const [keep, setKeep] = useState<Home>(home);
  const effectiveKeep: Home = !agentAccount
    ? keep
    : provider
      ? existingLocalHome
      : (resolvedHome ?? { node: selected });
  const [models, setModels] = useState<Chosen>(() =>
    Object.fromEntries(Object.entries(provider?.models ?? {}).map(([d, m]) => [d, m.ids])),
  );
  const [modelMode, setModelMode] = useState<ProviderModelMode>(
    () => provider?.modelMode || ProviderModelMode.ALL,
  );
  const [modelPatterns, setModelPatterns] = useState<string[]>(() => [
    ...(provider?.modelPatterns ?? []),
  ]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [signInCode, setSignInCode] = useState("");
  const catalog =
    draft.kind === "catalog" ? catalogs.find((c) => c.id === draft.provider) : undefined;
  const wanted = spokenDialects(agents);
  const dialects = dialectsOf(draft, catalog, wanted);
  const target = targetOf(draft);
  const asked =
    endpoint && dialects.length > 0 && (draft.kind === "catalog" || draft.baseUrl.trim() !== "");
  const resolution = useResolution(client, asked ? target : undefined, dialects);
  const resolves = resolution !== undefined && resolution.problems.length === 0;
  const machine = (key: string) => machines.find((m) => m.key === key);
  const plan = savePlan(
    provider?.id,
    agentAccount && provider ? existingLocalHome : home,
    effectiveKeep,
    selected,
    machines,
  );
  // Only a relay or a local server can take no key.
  const keyless = endpoint && draft.kind === "manual" && noKey;
  // One that took none needs its key once it takes one.
  const needsKey =
    !agentAccount &&
    plan.kind !== "unreachable" &&
    !keyless &&
    (plan.needsKey || provider?.noKey === true);
  // fetcher lists the models: the Node that saves, never another.
  const fetcher = fetchVia(plan, id, machines);
  const eligibleReady = !agentAccount || Boolean(provider) || resolvedHome !== undefined;
  const ready =
    name.trim() !== "" &&
    (!endpoint || (asked && resolves)) &&
    (!agentAccount || agentId !== "") &&
    eligibleReady &&
    plan.kind !== "unreachable" &&
    (!needsKey || secret.trim() !== "");
  const keptOn =
    agentAccount && !provider && !resolvedHome
      ? undefined
      : "node" in effectiveKeep
        ? machine(effectiveKeep.node)
        : undefined;
  const signIn = useProviderSignIn(agentAccount ? (keptOn?.client ?? client) : undefined);
  const signingIn = Boolean(signIn.state && signIn.state.phase !== "failed");
  const destinations = machines.map((m, index) => ({
    value: m.key,
    label: masked ? `#${index + 1} ***` : m.name,
  }));
  const eligibleDestinations = eligibleMachines.map((m, index) => ({
    value: m.key,
    label: masked ? `#${index + 1} ***` : m.name,
  }));
  // Kept on every machine, a URL naming the machine it is used on reaches
  // each one's own server.
  const ownHost =
    endpoint && !("node" in effectiveKeep) && machines.length > 1 ? loopbackHost(draft) : undefined;
  const users = usersOf({ kind, dialects, ...(agentId ? { agent: agentId } : {}) }, agents);
  const address = providerAddress({
    kind,
    target,
    ...(provider?.account ? { account: provider.account } : {}),
    ...(provider ? { state: provider.state } : {}),
  });
  const catalogName = (id: string) => catalogs.find((c) => c.id === id)?.name || id;
  // A live machine's reach, when a command is about to be sent.
  const reachable = (key: string) => machine(key)?.client.state === "connected";
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!ready || busy || signingIn) return;
    setBusy(true);
    setError("");
    const out = await saveAs(plan, id, machines, {
      reachable,
      newId: () => destinationId,
      save: (to, saved) =>
        machine(to)!.commands.saveProvider({
          ...saved,
          local: agentAccount ? true : saved.local,
          name: name.trim(),
          kind,
          ...(endpoint ? { target } : {}),
          ...(agentAccount ? { agent: agentId } : {}),
          dialects: endpoint ? dialects : [],
          secret: agentAccount || keyless ? "" : secret.trim(),
          noKey: agentAccount ? false : keyless,
          // Models of a dialect no longer used go with it.
          models:
            endpoint && modelMode === ProviderModelMode.PICKED ? chosenFor(models, dialects) : {},
          modelMode: endpoint ? modelMode : ProviderModelMode.UNSPECIFIED,
          modelPatterns: endpoint && modelMode === ProviderModelMode.PICKED ? modelPatterns : [],
        }),
    });
    setBusy(false);
    if (!out.ok) return setError(failureText(out.failure));
    if (endpoint && provider) {
      const seenIds = Object.values(provider.listed).flatMap((m) => m.ids);
      markModelsSeen(out.id, seenIds);
    }
    if (out.id !== provider?.id) navigate({ ...route, selection: { id: out.id } });
    setSecret("");
  };
  const failureText = (f: Failure) =>
    "rejected" in f
      ? t("command.rejected", { message: f.rejected })
      : t("providers.unreachable", {
          node: masked ? "***" : (machine(f.unreachable)?.name ?? f.unreachable),
        });
  const removeVia = provider && savePlan(provider.id, home, home, selected, machines);
  const remove = async () => {
    if (!provider || busy || removeVia?.kind !== "save") return;
    if (!reachable(removeVia.via)) return setError(failureText({ unreachable: removeVia.via }));
    setBusy(true);
    setError("");
    const out = await machine(removeVia.via)!.commands.deleteProvider(provider.id, provider);
    setBusy(false);
    if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
    navigate({ kind: "providers", ...(route.node ? { node: route.node } : {}) });
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-6">
      <div className="flex items-center gap-3">
        <HugeiconsIcon icon={preset?.icon ?? ApiIcon} strokeWidth={2} className="size-5 shrink-0" />
        <div className="flex min-w-0 flex-col">
          <Heading className="font-medium">
            {providerLabel(
              provider?.name ?? preset?.name ?? t("providers.endpointName"),
              false,
              masked,
            )}
          </Heading>
          <p className="break-words text-muted-foreground text-xs">
            {[
              providerReach(keptOn?.name, masked),
              users.length > 0 ? agentNames(users) : t("providers.unused"),
              masked && address ? "***" : address,
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
      </div>
      {usage && usage.windows.length > 0 && (
        <AgentAppProjectSection title={t("providers.usage")}>
          <PlanLimitsList row={usage} />
        </AgentAppProjectSection>
      )}
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel htmlFor="provider-name">{t("providers.name")}</FieldLabel>
          <Input
            id="provider-name"
            required
            type={masked ? "password" : "text"}
            value={name}
            maxLength={64}
            autoComplete="off"
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
        {endpoint && (
          <ProviderTargetFields
            agents={agents}
            draft={draft}
            catalog={catalog}
            wanted={wanted}
            dialects={dialects}
            resolution={resolution}
            catalogs={catalogs}
            catalogName={catalogName}
            onChange={setDraft}
          />
        )}
        {endpoint && draft.kind === "manual" && (
          <Field orientation="horizontal">
            <FieldLabel htmlFor="provider-no-key">{t("providers.noKey")}</FieldLabel>
            <Switch id="provider-no-key" checked={noKey} onCheckedChange={setNoKey} />
          </Field>
        )}
        {!keyless && !agentAccount && (
          <Field orientation="responsive">
            <FieldLabel htmlFor="provider-secret">
              {t(endpoint ? "providers.key" : "providers.token")}
            </FieldLabel>
            <Input
              id="provider-secret"
              type="password"
              required={needsKey}
              aria-invalid={
                (provider !== undefined && needsKey && secret.trim() === "") || undefined
              }
              value={secret}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setSecret(e.target.value)}
            />
            {provider && !needsKey && (
              <FieldDescription>
                {!masked && provider.keyHint
                  ? t("providers.keepSecret", { hint: provider.keyHint })
                  : t("providers.keepSecretPlain")}
              </FieldDescription>
            )}
          </Field>
        )}
        {agentAccount ? (
          canPickMachine ? (
            <Field orientation="responsive">
              <FieldLabel>{t("providers.keptOn")}</FieldLabel>
              <Select
                items={eligibleDestinations}
                value={resolvedHome?.node ?? eligibleMachines[0]!.key}
                onValueChange={(v) => {
                  if (typeof v === "string") setPickedNode(v);
                }}
              >
                <SelectTrigger className="w-full min-w-0" aria-label={t("providers.keptOn")}>
                  <SelectValue>
                    {keptOn && (
                      <span className="flex items-center gap-2">
                        <NodeIcon os={keptOn.os} />
                        {eligibleDestinations.find((d) => d.value === keptOn.key)?.label}
                      </span>
                    )}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent>
                  {eligibleMachines.map((m, index) => (
                    <SelectItem key={m.key} value={m.key}>
                      <NodeIcon os={m.os} />
                      {eligibleDestinations[index]!.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <FieldDescription>{t("providers.agentAccountLocalHint")}</FieldDescription>
              {plan.kind === "unreachable" && (
                <PrivateError>
                  {t("providers.unreachable", {
                    node: masked ? "***" : (machine(plan.node)?.name ?? plan.node),
                  })}
                </PrivateError>
              )}
            </Field>
          ) : (
            <Field orientation="responsive">
              <FieldLabel>{t("providers.keptOn")}</FieldLabel>
              <div className="flex flex-col gap-1">
                <span className="flex items-center gap-2 text-sm">
                  {keptOn && <NodeIcon os={keptOn.os} />}
                  {providerReach(keptOn?.name, masked)}
                </span>
                <FieldDescription>{t("providers.agentAccountLocalHint")}</FieldDescription>
                {plan.kind === "unreachable" && (
                  <PrivateError>
                    {t("providers.unreachable", {
                      node: masked ? "***" : (machine(plan.node)?.name ?? plan.node),
                    })}
                  </PrivateError>
                )}
              </div>
            </Field>
          )
        ) : (
          <Field orientation="responsive">
            <FieldLabel>{t("providers.keptOn")}</FieldLabel>
            <Select
              items={[{ value: allMachines, label: t("providers.everywhere") }, ...destinations]}
              value={"node" in keep ? keep.node : allMachines}
              onValueChange={(v) => {
                if (typeof v === "string") setKeep(v === allMachines ? everywhere : { node: v });
              }}
            >
              <SelectTrigger className="w-full min-w-0" aria-label={t("providers.keptOn")}>
                <SelectValue>
                  {keptOn ? (
                    <span className="flex items-center gap-2">
                      <NodeIcon os={keptOn.os} />
                      {destinations.find((d) => d.value === keptOn.key)?.label}
                    </span>
                  ) : (
                    t("providers.everywhere")
                  )}
                </SelectValue>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={allMachines}>{t("providers.everywhere")}</SelectItem>
                {machines.map((m, index) => (
                  <SelectItem key={m.key} value={m.key}>
                    <NodeIcon os={m.os} />
                    {destinations[index]!.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            {masked && machines.length > 0 && (
              <FieldDescription className="flex flex-wrap gap-2">
                {machines.map((m, index) => (
                  <span key={m.key}>
                    #{index + 1} <Masked value={m.name} />
                  </span>
                ))}
              </FieldDescription>
            )}
            {ownHost && (
              <FieldDescription>
                {t("providers.loopbackEverywhere", { host: ownHost })}
              </FieldDescription>
            )}
            {plan.kind === "unreachable" && (
              <PrivateError>
                {t("providers.unreachable", {
                  node: masked ? "***" : (machine(plan.node)?.name ?? plan.node),
                })}
              </PrivateError>
            )}
          </Field>
        )}
        {error && <PrivateError>{error}</PrivateError>}
      </FieldGroup>
      {agentAccount && provider && (
        <AgentAppProjectSection title={t("providers.accountSignIn")}>
          <div className="flex flex-col gap-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-muted-foreground text-sm">
                {provider.state === AgentState.READY ? (
                  <MaskedText
                    value={
                      [provider.account?.label, provider.account?.email]
                        .filter(Boolean)
                        .join(" · ") || t("providers.keepSecretPlain")
                    }
                  />
                ) : (
                  t("providers.ownSignedOut")
                )}
              </span>
              {!signIn.state && (
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={busy || plan.kind === "unreachable"}
                  onClick={() => {
                    setSignInCode("");
                    void signIn.start(provider.id);
                  }}
                >
                  {t(provider.state === AgentState.READY ? "providers.reSignIn" : "agents.signIn")}
                </Button>
              )}
            </div>
            {signIn.state && (
              <div className="flex flex-col gap-3 rounded-lg bg-muted p-4">
                {signIn.state.phase === "failed" ? (
                  <>
                    <PrivateError>
                      {signIn.state.problem
                        ? t("agents.signInFailed", { problem: signIn.state.problem })
                        : t("providers.signInFailedGeneric")}
                    </PrivateError>
                    <SignInLink kind="verification" url={signIn.state.verificationUrl} />
                    <div>
                      <Button type="button" size="sm" variant="ghost" onClick={signIn.cancel}>
                        {t("dialog.cancel")}
                      </Button>
                    </div>
                  </>
                ) : signIn.state.phase === "starting" ? (
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-muted-foreground text-sm">
                      {t("providers.signInStarting")}
                    </span>
                    <Button type="button" size="sm" variant="ghost" onClick={signIn.cancel}>
                      {t("dialog.cancel")}
                    </Button>
                  </div>
                ) : (
                  <>
                    <p className="text-muted-foreground text-xs">{t("providers.signInStepOpen")}</p>
                    <SignInLink kind="challenge" url={signIn.state.challenge?.url} />
                    <div className="flex flex-wrap items-center gap-2">
                      <Input
                        id="provider-signin-code"
                        type="password"
                        value={signInCode}
                        placeholder={t("providers.signInCodePlaceholder")}
                        autoComplete="off"
                        spellCheck={false}
                        disabled={signIn.state.phase === "submitting"}
                        onChange={(e) => setSignInCode(e.target.value)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter") {
                            e.preventDefault();
                            const trimmed = signInCode.trim();
                            if (trimmed && signIn.state?.phase === "challenge") {
                              setSignInCode("");
                              void signIn.submit(trimmed);
                            }
                          }
                        }}
                        className="min-w-0 flex-1"
                      />
                      <Button
                        type="button"
                        size="sm"
                        disabled={signIn.state.phase === "submitting" || signInCode.trim() === ""}
                        onClick={() => {
                          const trimmed = signInCode.trim();
                          if (!trimmed) return;
                          setSignInCode("");
                          void signIn.submit(trimmed);
                        }}
                      >
                        {t(
                          signIn.state.phase === "submitting"
                            ? "providers.signInSubmitting"
                            : "providers.signInSubmit",
                        )}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => {
                          setSignInCode("");
                          signIn.cancel();
                        }}
                      >
                        {t("dialog.cancel")}
                      </Button>
                    </div>
                  </>
                )}
              </div>
            )}
          </div>
        </AgentAppProjectSection>
      )}
      {endpoint && (
        <ProviderModels
          client={fetcher && machine(fetcher.node)?.client}
          agents={agents}
          ask={{ id, target, dialects, secret: keyless ? "" : secret.trim(), noKey: keyless }}
          ready={resolves}
          saved={
            fetcher?.holds === true &&
            provider?.noKey === keyless &&
            provider?.target !== undefined &&
            equals(ProviderTargetSchema, provider.target, target)
          }
          {...(provider
            ? {
                listed: Object.fromEntries(
                  Object.entries(provider.listed).map(([d, m]) => [d, m.ids]),
                ),
                listedMs: provider.listedMs,
                modelMeta: provider.modelMeta,
              }
            : {})}
          mode={modelMode}
          chosen={models}
          patterns={modelPatterns}
          onModeChange={setModelMode}
          onChange={setModels}
          onPatternsChange={setModelPatterns}
        />
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" disabled={!ready || busy || signingIn}>
          {t("providers.save")}
        </Button>
        {provider && preset && (
          <Button
            variant="ghost"
            render={<a href={routeHref({ ...route, selection: { preset: preset.id } })} />}
          >
            {t("providers.addAnother")}
          </Button>
        )}
        {provider && (
          <Button
            type="button"
            variant="destructive"
            disabled={busy || signingIn || removeVia?.kind !== "save"}
            onClick={() => setDeleting(true)}
          >
            {t("providers.delete")}
          </Button>
        )}
      </div>
      {provider && (
        <AlertDialog open={deleting} onOpenChange={setDeleting}>
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>
                {t("providers.deleteTitle", { name: providerLabel(provider.name, false, masked) })}
              </AlertDialogTitle>
              <AlertDialogDescription>
                {t(agentAccount ? "providers.deleteAgentAccountHint" : "providers.deleteHint")}
              </AlertDialogDescription>
            </AlertDialogHeader>
            {error && <PrivateError>{error}</PrivateError>}
            <AlertDialogFooter>
              <AlertDialogCancel disabled={busy}>{t("dialog.cancel")}</AlertDialogCancel>
              <AlertDialogAction variant="destructive" disabled={busy} onClick={remove}>
                {t("providers.delete")}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </form>
  );
}

function SignInLink({
  url,
  kind,
}: {
  url: string | undefined;
  kind: "challenge" | "verification";
}) {
  if (useMasking() || !url) return null;
  const link = providerAccountLink(url, kind);
  if (!link) return null;
  return (
    <a
      href={link.href}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex min-w-0 items-center gap-1 text-foreground text-sm underline underline-offset-4"
    >
      <span className="truncate">
        {link.host}
        {link.pathname === "/" ? "" : link.pathname}
      </span>
      <HugeiconsIcon icon={LinkSquare02Icon} strokeWidth={2} className="size-3 shrink-0" />
    </a>
  );
}

// useResolution is the Node's resolution of target for dialects, asked
// once the target rests; undefined while there is none to ask about, or
// until it answers.
function useResolution(
  client: Remote,
  target: ReturnType<typeof targetOf> | undefined,
  dialects: string[],
): ProviderResolution | undefined {
  const key = target ? JSON.stringify([target.target, dialects]) : "";
  const [answer, setAnswer] = useState<{ key: string; resolution: ProviderResolution }>();
  // biome-ignore lint/correctness/useExhaustiveDependencies: key stands for target and dialects
  useEffect(() => {
    if (!target) return;
    let live = true;
    const timer = setTimeout(() => {
      resolveProvider(client, target, dialects).then(
        (resolution) => live && setAnswer({ key, resolution }),
        () => {},
      );
    }, resolveAfter);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [client, key]);
  return answer?.key === key ? answer.resolution : undefined;
}
