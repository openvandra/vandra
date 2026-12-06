import type { Remote } from "@bowl42/keywire/state";
import { type Antigravity, saveAntigravity, usesACP } from "@vandra/app";
import { useState } from "react";
import { Field, FieldError, FieldGroup, FieldTitle } from "@/components/ui/field";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "../shared/messages.ts";

export function AntigravitySettings({
  client,
  held,
}: {
  client: Remote;
  held: Antigravity | undefined;
}) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const change = async (acp: boolean) => {
    setPending(true);
    setError("");
    try {
      const out = await saveAntigravity(client, acp);
      if (!out.accepted) setError(t("command.rejected", { message: out.message }));
    } finally {
      setPending(false);
    }
  };
  return (
    <FieldGroup>
      <Field orientation="responsive">
        <FieldTitle id="antigravity-mode">Antigravity</FieldTitle>
        <ToggleGroup
          size="sm"
          variant="outline"
          spacing={0}
          aria-labelledby="antigravity-mode"
          value={[usesACP(held) ? "acp" : "terminal"]}
          disabled={pending}
          onValueChange={(values: string[]) => {
            if (values[0]) void change(values[0] === "acp");
          }}
        >
          <ToggleGroupItem value="terminal">Terminal</ToggleGroupItem>
          <ToggleGroupItem value="acp">ACP</ToggleGroupItem>
        </ToggleGroup>
      </Field>
      {error && <FieldError>{error}</FieldError>}
    </FieldGroup>
  );
}
