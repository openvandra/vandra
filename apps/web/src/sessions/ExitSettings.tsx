import type { Remote } from "@bowl42/keywire/state";
import { create } from "@bufbuild/protobuf";
import {
  addExit,
  createExitOffer,
  type Engine,
  ExitEntrySchema,
  listEngines,
  removeExit,
  revokeExitGrant,
} from "@vandra/app";
import { useEffect, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { CopyButton } from "@/components/copy-button";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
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
import type { NodeModel } from "./nodeModels.ts";

export function ExitSettings({ client, model }: { client: Remote; model: NodeModel }) {
  const [engines, setEngines] = useState<Engine[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [days, setDays] = useState("7");
  const [offer, setOffer] = useState("");
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    void listEngines(client)
      .then((value) => {
        if (live) setEngines(value);
      })
      .catch((e) => {
        if (live) setError(String(e));
      });
    return () => {
      live = false;
    };
  }, [client]);
  const entries = engines.flatMap((e) => [
    ...(e.models.length
      ? [{ key: `${e.agent}/`, label: `${e.name} · own sign-in`, agent: e.agent, provider: "" }]
      : []),
    ...e.providers.map((p) => ({
      key: `${e.agent}/${p.id}`,
      label: `${e.name} · ${p.name}`,
      agent: e.agent,
      provider: p.id,
    })),
  ]);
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
    <>
      <AgentAppProjectSection title="Let someone use this machine">
        <FieldGroup>
          <FieldDescription>
            Choose the sign-ins and providers this machine may use to answer their model turns.
            Provider keys stay here.
          </FieldDescription>
          {entries.length === 0 && (
            <FieldDescription>No agents on this machine currently answer bridges.</FieldDescription>
          )}
          {entries.map((e) => (
            <Field key={e.key} orientation="horizontal">
              <Checkbox
                id={`exit-entry-${e.key}`}
                checked={selected.includes(e.key)}
                onCheckedChange={(on) =>
                  setSelected((now) => (on ? [...now, e.key] : now.filter((k) => k !== e.key)))
                }
              />
              <FieldLabel htmlFor={`exit-entry-${e.key}`}>{e.label}</FieldLabel>
            </Field>
          ))}
          <Field>
            <FieldLabel htmlFor="exit-days">Grant expires after (days)</FieldLabel>
            <Input
              id="exit-days"
              type="number"
              min="1"
              max="366"
              value={days}
              onChange={(e) => setDays(e.target.value)}
            />
          </Field>
          <Field>
            <Button
              disabled={
                busy ||
                selected.length === 0 ||
                !Number.isInteger(Number(days)) ||
                Number(days) < 1 ||
                Number(days) > 366
              }
              onClick={() =>
                void run(async () =>
                  setOffer(
                    await createExitOffer(
                      client,
                      entries
                        .filter((e) => selected.includes(e.key))
                        .map((e) =>
                          create(ExitEntrySchema, { agent: e.agent, provider: e.provider }),
                        ),
                      BigInt(Date.now() + Number(days) * 86400000),
                    ),
                  ),
                )
              }
            >
              Create offer
            </Button>
            <FieldDescription>The offer is single-use and expires in 15 minutes.</FieldDescription>
          </Field>
          {offer && (
            <Field>
              <FieldLabel htmlFor="exit-offer">Offer code</FieldLabel>
              <Input id="exit-offer" value={offer} readOnly />
              <CopyButton value={offer} />
            </Field>
          )}
          <ItemGroup>
            {model.exitGrants.map((g) => (
              <Item key={Array.from(g.id).join("-")}>
                <ItemContent>
                  <ItemTitle>
                    {g.entries
                      .map((e) => `${e.agent}${e.provider ? " · provider" : " · own sign-in"}`)
                      .join(", ")}
                  </ItemTitle>
                  <ItemDescription>
                    {g.revoked
                      ? "Revoked"
                      : Number(g.expiresMs) <= Date.now()
                        ? "Expired"
                        : g.caller.length
                          ? "Active"
                          : "Waiting to be redeemed"}{" "}
                    · {g.turns.toString()} turns · {g.inputTokens.toString()} input /{" "}
                    {g.outputTokens.toString()} output tokens · expires{" "}
                    {new Date(Number(g.expiresMs)).toLocaleString()}
                  </ItemDescription>
                </ItemContent>
                <ItemActions>
                  <Button
                    variant="outline"
                    disabled={busy || g.revoked}
                    onClick={() => void run(() => revokeExitGrant(client, g.id))}
                  >
                    Revoke
                  </Button>
                </ItemActions>
              </Item>
            ))}
          </ItemGroup>
        </FieldGroup>
      </AgentAppProjectSection>
      <AgentAppProjectSection title="Add an exit">
        <FieldGroup>
          <Field>
            <FieldLabel htmlFor="exit-code">Offer code</FieldLabel>
            <Input
              id="exit-code"
              value={code}
              onChange={(e) => setCode(e.target.value)}
              placeholder="vandra-exit:…"
            />
            <FieldDescription>
              The host sees bridged turns in clear. Content goes through that machine.
            </FieldDescription>
            <Button
              disabled={busy || !code.trim()}
              onClick={() =>
                void run(async () => {
                  await addExit(client, code);
                  setCode("");
                })
              }
            >
              Add exit
            </Button>
          </Field>
          <ItemGroup>
            {model.exits
              .filter((e) => !e.removed)
              .map((e) => (
                <Item key={e.id}>
                  <ItemContent>
                    <ItemTitle>{e.host?.name ?? "Exit"}</ItemTitle>
                    <ItemDescription>{e.providers.length} entries</ItemDescription>
                  </ItemContent>
                  <ItemActions>
                    <Button
                      variant="outline"
                      disabled={busy}
                      onClick={() => void run(() => removeExit(client, e.id))}
                    >
                      Remove
                    </Button>
                  </ItemActions>
                </Item>
              ))}
          </ItemGroup>
          {error && <FieldError>{error}</FieldError>}
        </FieldGroup>
      </AgentAppProjectSection>
    </>
  );
}
