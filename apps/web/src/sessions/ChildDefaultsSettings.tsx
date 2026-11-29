import type { Remote } from "@bowl42/keywire/state";
import { type Agent, type ChildDefaults, type Provider, saveChildDefaults } from "@vandra/app";
import { useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { FieldError } from "@/components/ui/field";
import { t } from "../shared/messages.ts";
import { ChildDefaultsRows } from "./ChildDefaultsRows.tsx";
import { type DefaultsForm, formOf, initOf } from "./childDefaults.ts";
import { settingsSection } from "./settingsSections.ts";

// ChildDefaultsSettings is what sessions agents start run, for the
// Network: set through client's Node for all of them, each change as it
// is made.
export function ChildDefaultsSettings({
  client,
  held,
  agents,
  providers,
}: {
  client: Remote;
  held: ChildDefaults | undefined;
  agents: Agent[];
  providers: Provider[];
}) {
  // Changed elsewhere, it starts again from what is held.
  return (
    <AgentAppProjectSection id={settingsSection.childDefaults} title={t("childDefaults.title")}>
      <Rows
        key={String(held?.changedMs ?? "")}
        client={client}
        held={held}
        agents={agents}
        providers={providers}
      />
    </AgentAppProjectSection>
  );
}

function Rows({
  client,
  held,
  agents,
  providers,
}: {
  client: Remote;
  held: ChildDefaults | undefined;
  agents: Agent[];
  providers: Provider[];
}) {
  const [form, setForm] = useState(() => formOf(held));
  const [error, setError] = useState("");
  const change = async (next: DefaultsForm) => {
    setForm(next);
    setError("");
    const out = await saveChildDefaults(client, initOf(next));
    if (!out.accepted) {
      setForm(formOf(held));
      setError(t("command.rejected", { message: out.message }));
    }
  };
  return (
    <>
      <ChildDefaultsRows
        form={form}
        onChange={(next) => void change(next)}
        agents={agents}
        providers={providers}
      />
      {error && <FieldError>{error}</FieldError>}
    </>
  );
}
