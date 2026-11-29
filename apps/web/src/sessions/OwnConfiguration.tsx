import { type Agent, AgentState, type AppCommands } from "@vandra/app";
import { useState } from "react";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";
import { t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { agentIcon } from "./agentIcon.tsx";
import { type OwnNode, ownAgents } from "./providerPlaces.ts";

// OwnConfigurations are a Node's agents' own configurations, as a
// provider's page: how each signs in, and whether conversations may run
// on it.
export function OwnConfigurations({ node, commands }: { node: OwnNode; commands: AppCommands }) {
  const [error, setError] = useState("");
  return (
    <div className="flex flex-col gap-6">
      <div className="flex items-center gap-3 [&_svg]:size-5 [&_svg]:shrink-0">
        <NodeIcon os={node.os} />
        <div className="flex min-w-0 flex-col">
          <h1 className="font-medium">{t("providers.own")}</h1>
          <p className="break-words text-muted-foreground text-xs">{node.name}</p>
        </div>
      </div>
      <FieldGroup>
        {ownAgents(node.agents).map((agent) => (
          <OwnSwitch key={agent.id} agent={agent} commands={commands} onError={setError} />
        ))}
      </FieldGroup>
      {error && <FieldError>{error}</FieldError>}
    </div>
  );
}

function OwnSwitch({
  agent,
  commands,
  onError,
}: {
  agent: Agent;
  commands: AppCommands;
  onError: (error: string) => void;
}) {
  const [busy, setBusy] = useState(false);
  const change = async (on: boolean) => {
    if (busy) return;
    setBusy(true);
    onError("");
    const out = await commands.setOwnConfiguration(agent.id, !on);
    setBusy(false);
    if (!out.accepted) onError(t("command.rejected", { message: out.message }));
  };
  const account = agent.account;
  const about =
    agent.state === AgentState.SIGNED_OUT
      ? t("providers.ownSignedOut")
      : [account?.label, account?.email].filter(Boolean).join(" · ");
  const id = `own-${agent.id}`;
  return (
    <Field orientation="horizontal">
      <FieldContent>
        <FieldLabel htmlFor={id} className="[&_svg]:size-3.5">
          {agentIcon(agent.id)}
          {agent.name || agent.id}
        </FieldLabel>
        {about && <FieldDescription>{about}</FieldDescription>}
      </FieldContent>
      <div className="flex">
        <Switch
          id={id}
          checked={!agent.ownOff}
          disabled={busy}
          onCheckedChange={(on) => void change(on)}
        />
      </div>
    </Field>
  );
}
