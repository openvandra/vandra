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
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { t } from "../shared/messages.ts";
import { PlanLimitsList } from "./PlanLimits.tsx";
import { ProviderModels } from "./ProviderModels.tsx";
import { ProviderTargetFields } from "./ProviderTargetFields.tsx";
import type { ProviderPreset } from "./providerCatalog.ts";
import { type Chosen, chosenFor } from "./providerModels.ts";
import {
  agentNames,
  providerAddress,
  providerReach,
  spokenDialects,
  usersOf,
} from "./providers.ts";
import { dialectsOf, draftOf, type TargetDraft, targetOf } from "./providerTarget.ts";
import { navigate, type Route, routeHref } from "./route.ts";

// resolveAfter is how long a target rests before the Node resolves it.
const resolveAfter = 300;

export function ProviderForm({
  client,
  agents,
  provider,
  preset,
  catalogs,
  commands,
  route,
  node,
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
  commands: AppCommands;
  route: Extract<Route, { kind: "providers" }>;
  // node names the Node the provider is saved on.
  node: string;
  // usage is what was seen of an account's plan.
  usage?: ProviderLimits | undefined;
  // page is set where the form is the whole page, its name the page's heading.
  page?: boolean;
}) {
  const Heading = page ? "h1" : "h2";
  const [id] = useState(() => provider?.id ?? newId());
  const kind = provider?.kind ?? preset?.kind ?? ProviderKind.ENDPOINT;
  const endpoint = kind === ProviderKind.ENDPOINT;
  const [name, setName] = useState(provider?.name ?? preset?.name ?? "");
  const [draft, setDraft] = useState<TargetDraft>(() => draftOf(provider, preset?.catalog?.id));
  const [secret, setSecret] = useState("");
  const [local, setLocal] = useState(provider?.local ?? false);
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
  const ready =
    name.trim() !== "" &&
    (!endpoint || (asked && resolves)) &&
    (provider !== undefined || secret.trim() !== "");
  const users = usersOf({ kind, dialects }, agents);
  const address = providerAddress({ kind, target });
  const catalogName = (id: string) => catalogs.find((c) => c.id === id)?.name || id;
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!ready || busy) return;
    setBusy(true);
    setError("");
    const out = await commands.saveProvider({
      id,
      name: name.trim(),
      kind,
      ...(endpoint ? { target } : {}),
      dialects: endpoint ? dialects : [],
      secret: secret.trim(),
      // Models of a dialect no longer used go with it.
      models: endpoint ? chosenFor(models, dialects) : {},
      local,
    });
    setBusy(false);
    if (!out.accepted) return setError(t("command.rejected", { message: out.message }));
    if (!provider) navigate({ ...route, selection: { id } });
    setSecret("");
  };
  const remove = async () => {
    if (!provider || busy) return;
    setBusy(true);
    setError("");
    const out = await commands.deleteProvider(provider.id);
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
            {provider?.name ?? preset?.name ?? t("providers.endpointName")}
          </Heading>
          <p className="break-words text-muted-foreground text-xs">
            {[
              providerReach({ local }, node),
              users.length > 0 ? agentNames(users) : t("providers.unused"),
              address,
            ]
              .filter(Boolean)
              .join(" · ")}
          </p>
        </div>
      </div>
      {usage && usage.windows.length > 0 && (
        <AgentAppProjectSection title={t("providers.usage")}>
          <PlanLimitsList row={usage} dated />
        </AgentAppProjectSection>
      )}
      <FieldGroup>
        <Field orientation="responsive">
          <FieldLabel htmlFor="provider-name">{t("providers.name")}</FieldLabel>
          <Input
            id="provider-name"
            required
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
            catalogName={catalogName}
            onChange={setDraft}
          />
        )}
        <Field orientation="responsive">
          <FieldLabel htmlFor="provider-secret">
            {t(endpoint ? "providers.key" : "providers.token")}
          </FieldLabel>
          <Input
            id="provider-secret"
            type="password"
            value={secret}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setSecret(e.target.value)}
          />
          {provider && (
            <FieldDescription>
              {provider.keyHint
                ? t("providers.keepSecret", { hint: provider.keyHint })
                : t("providers.keepSecretPlain")}
            </FieldDescription>
          )}
        </Field>
        <Field orientation="responsive">
          <FieldLabel htmlFor="provider-local">{t("providers.keepOn", { node })}</FieldLabel>
          <div className="flex">
            <Switch id="provider-local" checked={local} onCheckedChange={setLocal} />
          </div>
        </Field>
        {error && <FieldError>{error}</FieldError>}
      </FieldGroup>
      {endpoint && (
        <ProviderModels
          client={client}
          agents={agents}
          ask={{ id, target, dialects, secret: secret.trim() }}
          ready={resolves}
          saved={
            provider?.target !== undefined && equals(ProviderTargetSchema, provider.target, target)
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
            disabled={busy}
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
                {t("providers.deleteTitle", { name: provider.name })}
              </AlertDialogTitle>
              <AlertDialogDescription>{t("providers.deleteHint")}</AlertDialogDescription>
            </AlertDialogHeader>
            {error && <FieldError>{error}</FieldError>}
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
