import type { CommandOutcome, Remote } from "@bowl42/keywire/state";
import { CheckmarkCircle02Icon, RefreshIcon, Settings01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import {
  type Agent,
  AgentState,
  type AppCommands,
  ownProvidersOf,
  refreshAgents,
} from "@vandra/app";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverHeader,
  PopoverTitle,
  PopoverTrigger,
} from "@/components/ui/popover";
import { Switch } from "@/components/ui/switch";
import { toast } from "@/components/ui/toast";
import { Masked, MaskedText } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { type OwnNode, ownAgents } from "./providerPlaces.ts";

// OwnConfigurations are a Node's agents' own configurations, as a
// provider's page: how each signs in, and whether conversations may run
// on it.
export function OwnConfigurations({
  client,
  node,
  commands,
}: {
  client: Remote;
  node: OwnNode;
  commands: AppCommands;
}) {
  const [error, setError] = useState("");
  return (
    <div className="flex flex-col gap-6">
      <div className="flex items-center gap-3 [&_svg]:size-5 [&_svg]:shrink-0">
        <NodeIcon os={node.os} />
        <div className="flex min-w-0 flex-col">
          <h1 className="font-medium">{t("providers.own")}</h1>
          <p className="break-words text-muted-foreground text-xs">
            <Masked value={node.name} />
          </p>
        </div>
      </div>
      <FieldGroup>
        {ownAgents(node.agents).map((agent) => (
          <OwnSwitch
            key={agent.id}
            client={client}
            agent={agent}
            commands={commands}
            onError={setError}
          />
        ))}
      </FieldGroup>
      {error && <FieldError>{error}</FieldError>}
    </div>
  );
}

function OwnSwitch({
  client,
  agent,
  commands,
  onError,
}: {
  client: Remote;
  agent: Agent;
  commands: AppCommands;
  onError: (error: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [refreshAccepted, setRefreshAccepted] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const name = agent.name || agent.id;
  const run = async (intent: () => Promise<CommandOutcome>) => {
    if (busy) return;
    setBusy(true);
    onError("");
    const out = await intent();
    setBusy(false);
    if (!out.accepted) onError(t("command.rejected", { message: out.message }));
  };
  const change = (on: boolean) => run(() => commands.setOwnConfiguration(agent.id, !on));
  const changeProvider = (provider: string, show: boolean) =>
    run(() => commands.setOwnProviderShown(agent.id, provider, show));
  // What the agent offers is asked again now: its own configuration may
  // have changed since the Node last looked.
  const sync = async () => {
    if (busy || refreshing) return;
    setBusy(true);
    setRefreshing(true);
    setRefreshAccepted(false);
    onError("");
    try {
      const out = await refreshAgents(client, agent.id);
      if (!out.accepted) {
        onError(t("command.rejected", { message: out.message }));
        return;
      }
      setRefreshAccepted(true);
      toast.add({ title: t("providers.ownRefreshRequested", { name }) });
    } catch (e) {
      onError(
        t("command.rejected", {
          message: e instanceof Error ? e.message : String(e),
        }),
      );
    } finally {
      setBusy(false);
      setRefreshing(false);
    }
  };
  useEffect(() => {
    if (!refreshAccepted) return;
    const timeout = window.setTimeout(() => setRefreshAccepted(false), 1400);
    return () => window.clearTimeout(timeout);
  }, [refreshAccepted]);
  const account = agent.account;
  const providers = ownProvidersOf(agent);
  const about =
    agent.state === AgentState.SIGNED_OUT
      ? t("providers.ownSignedOut")
      : providers.length > 0
        ? account?.email || ""
        : [account?.label, account?.email].filter(Boolean).join(" · ");
  const id = `own-${agent.id}`;
  return (
    <Field orientation="horizontal">
      <div className="grid w-full grid-cols-[minmax(0,1fr)_auto_auto_auto] items-center gap-x-2 gap-y-1">
        <FieldContent className="col-start-1 row-start-1">
          <FieldLabel htmlFor={id} className="[&_svg]:size-3.5">
            {agentIcon(agent.id)}
            {name}
          </FieldLabel>
          {about && (
            <FieldDescription>
              {/* An agent's account names every provider it signs in to;
                  give each its own space rather than one run-on line. */}
              <span className="flex flex-wrap gap-x-3 gap-y-1">
                {about.split(", ").map((part) => (
                  <span key={part}>
                    <MaskedText value={part} />
                  </span>
                ))}
              </span>
            </FieldDescription>
          )}
        </FieldContent>
        <Button
          variant="ghost"
          size="icon-sm"
          className="relative col-start-2 row-start-1 touch-target"
          aria-label={t(refreshing ? "providers.ownSyncing" : "providers.ownSync", { name })}
          disabled={busy || refreshing}
          onClick={() => void sync()}
        >
          {refreshAccepted ? (
            <HugeiconsIcon
              icon={CheckmarkCircle02Icon}
              strokeWidth={2}
              className="animate-in zoom-in-75 motion-pop motion-reduce:animate-none"
            />
          ) : (
            <HugeiconsIcon
              icon={RefreshIcon}
              strokeWidth={2}
              className={refreshing ? "animate-spin motion-reduce:animate-none" : ""}
            />
          )}
        </Button>
        {providers.length > 0 && (
          <Popover open={settingsOpen} onOpenChange={setSettingsOpen}>
            <PopoverTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="relative col-start-3 row-start-1 touch-target"
                  aria-label={t("providers.ownProviderSettings", { name })}
                />
              }
            >
              <HugeiconsIcon
                icon={Settings01Icon}
                strokeWidth={2}
                className={`transition-transform motion-reduce:transition-none ${settingsOpen ? "rotate-45" : ""}`}
              />
            </PopoverTrigger>
            <PopoverContent
              align="end"
              sheetTitle={t("providers.ownPickerProviders")}
              className="w-80"
            >
              <PopoverHeader>
                <PopoverTitle>{t("providers.ownPickerProviders")}</PopoverTitle>
                <PopoverDescription>
                  {t("providers.ownPickerProvidersDescription")}
                </PopoverDescription>
              </PopoverHeader>
              <div className="flex flex-col gap-1">
                {providers.map((provider) => (
                  <div
                    key={provider.id}
                    className="flex items-center justify-between gap-4 rounded-md px-2 py-2 transition-colors hover:bg-muted/50 motion-reduce:transition-none"
                  >
                    <label
                      htmlFor={`${id}-${provider.id}`}
                      className="min-w-0 cursor-pointer text-sm"
                    >
                      {provider.label}
                    </label>
                    <Switch
                      id={`${id}-${provider.id}`}
                      aria-label={t("providers.ownProviderShow", { name: provider.label })}
                      checked={!agent.ownHiddenProviders.includes(provider.id)}
                      disabled={busy}
                      onCheckedChange={(on) => void changeProvider(provider.id, on)}
                    />
                  </div>
                ))}
              </div>
            </PopoverContent>
          </Popover>
        )}
        <Switch
          id={id}
          className="col-start-4 row-start-1"
          checked={!agent.ownOff}
          disabled={busy}
          onCheckedChange={(on) => void change(on)}
        />
      </div>
    </Field>
  );
}
