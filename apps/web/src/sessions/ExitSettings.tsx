import type { Remote } from "@bowl42/keywire/state";
import { addExit, type ExitStatus, exitStatuses, removeExit } from "@vandra/app";
import { useEffect, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemTitle,
} from "@/components/ui/item";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { getMessageLocale } from "../shared/messages.ts";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { grantEnd } from "./grantExpiry.ts";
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
  const [dialAddresses, setDialAddresses] = useState("");
  const [busy, setBusy] = useState(false);
  const masked = useMasking();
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
          <FieldDescription>
            {t("exits.offNodes", { nodes: masked ? "***" : offNodes.join(", ") })}
          </FieldDescription>
        )}
        <Field>
          <FieldLabel htmlFor="exit-code">{t("exits.offer")}</FieldLabel>
          <Input
            type={masked ? "password" : "text"}
            id="exit-code"
            value={code}
            onChange={(e) => setCode(e.target.value)}
            placeholder="vandra-exit:…"
          />
          <FieldDescription>{t("exits.disclosure")}</FieldDescription>
        </Field>
        <Field>
          <FieldLabel htmlFor="exit-dial-addresses">{t("exits.dialAddresses")}</FieldLabel>
          <Input
            type={masked ? "password" : "text"}
            id="exit-dial-addresses"
            aria-describedby="exit-dial-description"
            value={dialAddresses}
            onChange={(e) => setDialAddresses(e.target.value)}
            placeholder="192.168.1.10:7879"
            maxLength={1024}
            disabled={busy}
          />
          <FieldDescription id="exit-dial-description">
            {t("exits.dialDescription")}
          </FieldDescription>
        </Field>
        <Button
          disabled={busy || !code.trim()}
          onClick={() =>
            void run(async () => {
              await addExit(
                client,
                code,
                dialAddresses
                  .trim()
                  .split(/[\s,]+/)
                  .filter(Boolean),
              );
              setCode("");
              setDialAddresses("");
            })
          }
        >
          {t("exits.add")}
        </Button>
        <ItemGroup>
          {model.exits
            .filter((e) => !e.removed)
            .map((e) => {
              const status = statuses.find((row) => row.id === e.id);
              const reachability = status?.reachability ?? "unknown";
              const end = status && grantEnd(status.expiresMs);
              return (
                <Item key={e.id}>
                  <ItemContent>
                    <ItemTitle>
                      <Masked value={e.host?.name ?? ""} />
                    </ItemTitle>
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
                    {reachability === "reachable" && status?.plaintextFallback && (
                      <ItemDescription>{t("exits.plaintextFallback")}</ItemDescription>
                    )}
                    {end && (
                      <ItemDescription>
                        {end === "none"
                          ? t("lending.noExpiry")
                          : t("lending.expires", {
                              date: end.toLocaleDateString(getMessageLocale()),
                            })}
                      </ItemDescription>
                    )}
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
