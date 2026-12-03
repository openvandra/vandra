import type { Remote } from "@bowl42/keywire/state";
import { addExit, type ExitStatus, exitStatuses, removeExit } from "@vandra/app";
import { useEffect, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import { useMessages } from "../shared/useMessages.ts";
import type { NodeModel } from "./nodeModels.ts";

export function ExitSettings({
  client,
  model,
  offNodes,
}: {
  client: Remote;
  model: NodeModel;
  offNodes: string[];
}) {
  const t = useMessages();
  const [statuses, setStatuses] = useState<ExitStatus[]>([]);
  useEffect(() => {
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      try {
        const rows = await exitStatuses(client);
        if (active) setStatuses(rows);
      } catch {
        if (active) setStatuses([]);
      } finally {
        if (active) timer = setTimeout(() => void refresh(), 15_000);
      }
    };
    void refresh();
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [client]);
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const run = async (action: () => Promise<unknown>) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await action();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <AgentAppProjectSection title={t("exits.add")}>
      <FieldGroup>
        {offNodes.length > 0 && (
          <FieldDescription>{t("exits.offNodes", { nodes: offNodes.join(", ") })}</FieldDescription>
        )}
        <Field>
          <FieldLabel htmlFor="exit-code">{t("exits.offer")}</FieldLabel>
          <Input
            id="exit-code"
            value={code}
            onChange={(e) => setCode(e.target.value)}
            placeholder="vandra-exit:…"
          />
          <FieldDescription>{t("exits.disclosure")}</FieldDescription>
          <Button
            disabled={busy || !code.trim()}
            onClick={() =>
              void run(async () => {
                await addExit(client, code);
                setCode("");
              })
            }
          >
            {t("exits.add")}
          </Button>
        </Field>
        <ItemGroup>
          {model.exits
            .filter((e) => !e.removed)
            .map((e) => {
              const status = statuses.find((row) => row.id === e.id);
              const reachability = status?.reachability ?? "unknown";
              return (
                <Item key={e.id}>
                  <ItemContent>
                    <ItemTitle>{e.host?.name}</ItemTitle>
                    <ItemDescription>
                      {t(e.providers.length === 1 ? "exits.entry" : "exits.entries", {
                        count: e.providers.length,
                      })}
                    </ItemDescription>
                    <ItemDescription>
                      {t(
                        reachability === "revoked"
                          ? "lending.revoked"
                          : reachability === "expired"
                            ? "lending.expired"
                            : reachability === "reachable"
                              ? "exits.reachable"
                              : reachability === "unreachable"
                                ? "exits.unreachable"
                                : "exits.unknown",
                      )}
                    </ItemDescription>
                    {status && (
                      <ItemDescription>
                        {t("exits.usage", {
                          turns: status.turns.toLocaleString(),
                          input: status.inputTokens.toLocaleString(),
                          output: status.outputTokens.toLocaleString(),
                        })}
                      </ItemDescription>
                    )}
                  </ItemContent>
                  <ItemActions>
                    <Button
                      variant="outline"
                      disabled={busy}
                      onClick={() => void run(() => removeExit(client, e.id))}
                    >
                      {t("exits.remove")}
                    </Button>
                  </ItemActions>
                </Item>
              );
            })}
        </ItemGroup>
        {error && <FieldError>{error}</FieldError>}
      </FieldGroup>
    </AgentAppProjectSection>
  );
}
