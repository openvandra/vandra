import type { Remote } from "@bowl42/keywire/state";
import { type Antigravity, saveAntigravity, usesACP } from "@vandra/app";
import { useState } from "react";
import { Field, FieldGroup, FieldTitle } from "@/components/ui/field";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";

export function AntigravitySettings({
  client,
  held,
}: {
  client: Remote;
  held: Antigravity | undefined;
}) {
  const mode = useAntigravityMode(client);
  return (
    <FieldGroup>
      <Field orientation="responsive">
        <FieldTitle id="antigravity-mode">Antigravity</FieldTitle>
        <AntigravityToggle held={held} mode={mode} labelledBy="antigravity-mode" />
      </Field>
      {mode.error && <FieldError>{mode.error}</FieldError>}
    </FieldGroup>
  );
}

// AntigravityMode is the Network's Antigravity mode where a machine
// lists its Antigravity agents: the one place someone who left ACP for
// the terminal looks to come back.
export function AntigravityMode({
  client,
  held,
  id,
}: {
  client: Remote;
  held: Antigravity | undefined;
  id: string;
}) {
  const mode = useAntigravityMode(client);
  return (
    <div className="flex basis-full flex-wrap items-center gap-2 px-2">
      <span id={id}>{t("agents.antigravityMode")}</span>
      <AntigravityToggle held={held} mode={mode} labelledBy={id} />
      {mode.error && <FieldError>{mode.error}</FieldError>}
    </div>
  );
}

type Mode = ReturnType<typeof useAntigravityMode>;

function AntigravityToggle({
  held,
  mode,
  labelledBy,
}: {
  held: Antigravity | undefined;
  mode: Mode;
  labelledBy: string;
}) {
  return (
    <ToggleGroup
      size="sm"
      variant="outline"
      spacing={0}
      aria-labelledby={labelledBy}
      value={[usesACP(held) ? "acp" : "terminal"]}
      disabled={mode.pending}
      onValueChange={(values: string[]) => {
        if (values[0]) void mode.change(values[0] === "acp");
      }}
    >
      <ToggleGroupItem value="terminal">Terminal</ToggleGroupItem>
      <ToggleGroupItem value="acp">ACP</ToggleGroupItem>
    </ToggleGroup>
  );
}

// useAntigravityMode sends a choice of mode; the mode shown is the one
// the Nodes hold, and a refusal or a lost connection says so.
function useAntigravityMode(client: Remote) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const change = async (acp: boolean) => {
    setPending(true);
    setError("");
    try {
      const out = await saveAntigravity(client, acp);
      if (!out.accepted) setError(t("command.rejected", { message: out.message }));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setPending(false);
    }
  };
  return { pending, error, change };
}
