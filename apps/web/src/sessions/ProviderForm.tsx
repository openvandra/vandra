import type { Remote } from "@bowl42/keywire/state";
import { equals } from "@bufbuild/protobuf";
import { ApiIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  type Agent,
  type AppCommands,
  type CatalogProvider,
  newId,
  type Provider,
  ProviderKind,
  type ProviderLimits,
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
import { Masked, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { PrivateError } from "../shared/PrivateError.tsx";
import { PlanLimitsList } from "./PlanLimits.tsx";
import { ProviderModels } from "./ProviderModels.tsx";
import { ProviderTargetFields } from "./ProviderTargetFields.tsx";
import type { ProviderPreset } from "./providerCatalog.ts";
import {
  everywhere,
  type Failure,
  fetchVia,
  type Home,
  type HomeNode,
  saveAs,
  savePlan,
} from "./providerHome.ts";
import { type Chosen, chosenFor } from "./providerModels.ts";
import {
  agentNames,
  providerAddress,
  providerLabel,
  providerReach,
  spokenDialects,
  usersOf,
} from "./providers.ts";
import { dialectsOf, draftOf, loopbackHost, type TargetDraft, targetOf } from "./providerTarget.ts";
import { navigate, type Route, routeHref } from "./route.ts";

// ProviderMachine is a machine of the Network a provider can be kept on,
// with its Node's client and commands, which save it there.
export type ProviderMachine = HomeNode & { os?: string; client: Remote; commands: AppCommands };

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
  const [name, setName] = useState(provider?.name ?? preset?.name ?? "");
  const [draft, setDraft] = useState<TargetDraft>(() => draftOf(provider, preset?.catalog?.id));
  const [secret, setSecret] = useState("");
  const [noKey, setNoKey] = useState(provider?.noKey ?? false);
  const [keep, setKeep] = useState<Home>(home);
  const [models, setModels] = useState<Chosen>(() =>
    Object.fromEntries(Object.entries(provider?.models ?? {}).map(([d, m]) => [d, m.ids])),
  );
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [deleting, setDeleting] = useState(false);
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
  const plan = savePlan(provider?.id, home, keep, selected, machines);
  // Only a relay or a local server can take no key.
  const keyless = endpoint && draft.kind === "manual" && noKey;
  // One that took none needs its key once it takes one.
  const needsKey =
    plan.kind !== "unreachable" && !keyless && (plan.needsKey || provider?.noKey === true);
  // fetcher lists the models: the Node that saves, never another.
  const fetcher = fetchVia(plan, id, machines);
  const ready =
    name.trim() !== "" &&
    (!endpoint || (asked && resolves)) &&
    plan.kind !== "unreachable" &&
    (!needsKey || secret.trim() !== "");
  const keptOn = "node" in keep ? machine(keep.node) : undefined;
  const destinations = machines.map((m, index) => ({
    value: m.key,
    label: masked ? `#${index + 1} ***` : m.name,
  }));
  // Kept on every machine, a URL naming the machine it is used on reaches
  // each one's own server.
  const ownHost =
    endpoint && !("node" in keep) && machines.length > 1 ? loopbackHost(draft) : undefined;
  const users = usersOf({ kind, dialects }, agents);
  const address = providerAddress({ kind, target });
  const catalogName = (id: string) => catalogs.find((c) => c.id === id)?.name || id;
  // A live machine's reach, when a command is about to be sent.
  const reachable = (key: string) => machine(key)?.client.state === "connected";
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!ready || busy) return;
    setBusy(true);
    setError("");
    const out = await saveAs(plan, id, machines, {
      reachable,
      newId: () => destinationId,
      save: (to, saved) =>
        machine(to)!.commands.saveProvider({
          ...saved,
          name: name.trim(),
          kind,
          ...(endpoint ? { target } : {}),
          dialects: endpoint ? dialects : [],
          secret: keyless ? "" : secret.trim(),
          noKey: keyless,
          // Models of a dialect no longer used go with it.
          models: endpoint ? chosenFor(models, dialects) : {},
        }),
    });
    setBusy(false);
    if (!out.ok) return setError(failureText(out.failure));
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
        {!keyless && (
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
        {error && <PrivateError>{error}</PrivateError>}
      </FieldGroup>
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
              }
            : {})}
          chosen={models}
          onChange={setModels}
        />
      )}
      <div className="flex flex-wrap items-center gap-2">
        <Button type="submit" disabled={!ready || busy}>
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
            disabled={busy || removeVia?.kind !== "save"}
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
              <AlertDialogDescription>{t("providers.deleteHint")}</AlertDialogDescription>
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
