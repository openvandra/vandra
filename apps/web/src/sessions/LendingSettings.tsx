import { create, fromBinary } from "@bufbuild/protobuf";
import { ArrowRight01Icon, PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import {
  createExitOffer,
  type Engine,
  EXIT_GRANTS,
  EXIT_PARTICIPATION,
  ExitEntrySchema,
  ExitGrantSchema,
  ExitParticipationSchema,
  hostedExitEngines,
  revokeExitGrant,
  setExitEngineErrors,
  setExitGrantExpiry,
  setExitParticipation,
} from "@vandra/app";
import { useEffect, useState } from "react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useCollection } from "../node/hooks.ts";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { getMessageLocale } from "../shared/messages.ts";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { PrivateError } from "../shared/PrivateError.tsx";
import { useMessages } from "../shared/useMessages.ts";
import { CacheRewrite } from "./CacheRewrite.tsx";
import { cacheSum } from "./cacheRate.ts";
import { expiryFrom, grantEnd, maxGrantDays } from "./grantExpiry.ts";
import { compact } from "./usage.ts";

export function LendingSettings({ client }: { client: Remote }) {
  const t = useMessages();
  const participationRows = useCollection(client, EXIT_PARTICIPATION);
  const participation =
    participationRows?.[0] && fromBinary(ExitParticipationSchema, participationRows[0].data);
  const enabled = participation?.off === false;
  const rows = useCollection(client, EXIT_GRANTS);
  const grants = rows?.map((r) => fromBinary(ExitGrantSchema, r.data)) ?? [];
  const [engines, setEngines] = useState<Engine[]>([]);
  const [open, setOpen] = useState(false);
  const [selected, setSelected] = useState<string[]>([]);
  const [label, setLabel] = useState("");
  const [days, setDays] = useState("7");
  const [never, setNever] = useState(false);
  // The grant whose end is being changed, by its id's hex.
  const [editing, setEditing] = useState<string>();
  const masked = useMasking();
  const [offer, setOffer] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    if (!enabled) {
      setEngines([]);
      return;
    }
    setError("");
    void hostedExitEngines(client)
      .then((value) => {
        if (live) setEngines(value);
      })
      .catch((e) => {
        if (live) setError(String(e));
      });
    return () => {
      live = false;
    };
  }, [client, enabled]);
  const entries = engines.flatMap((e) => [
    ...(e.own
      ? [
          {
            key: `${e.agent}/`,
            // With no models listed, no guest can name one.
            label: [
              e.name,
              t("lending.own"),
              ...(e.models.length ? [] : [t("lending.noModels")]),
            ].join(" · "),
            agent: e.agent,
            provider: "",
            global: e.bridgeGlobalInstructions,
          },
        ]
      : []),
    ...e.providers.map((p) => ({
      key: `${e.agent}/${p.id}`,
      label: masked ? "***" : `${e.name} · ${p.name}`,
      agent: e.agent,
      provider: p.id,
      global: e.bridgeGlobalInstructions,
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
  if (!participation) return null;
  const hex = (id: Uint8Array) => Array.from(id, (b) => b.toString(16).padStart(2, "0")).join("");
  const chosen = expiryFrom(days, never);
  const expiryFields = (id: string) => (
    <>
      <Field orientation="horizontal">
        <Checkbox
          id={`${id}-never`}
          checked={never}
          onCheckedChange={(on) => setNever(on === true)}
        />
        <FieldLabel htmlFor={`${id}-never`}>{t("lending.noExpiry")}</FieldLabel>
      </Field>
      <Field orientation="responsive">
        <FieldLabel htmlFor={`${id}-days`}>{t("lending.days")}</FieldLabel>
        <Input
          id={`${id}-days`}
          type="number"
          min="1"
          max={String(maxGrantDays)}
          disabled={never}
          value={days}
          onChange={(e) => setDays(e.target.value)}
        />
      </Field>
    </>
  );
  const edited = grants.find((g) => hex(g.id) === editing);
  return (
    <AgentAppProjectSection title={t("lending.title")}>
      <ItemGroup>
        <Item>
          <ItemContent>
            <ItemTitle id="exit-participation-label">{t("exits.title")}</ItemTitle>
            <ItemDescription>{t(enabled ? "exits.machineOn" : "exits.machineOff")}</ItemDescription>
          </ItemContent>
          <ItemActions>
            <Tooltip>
              <TooltipTrigger render={<span className="inline-flex min-w-0" />}>
                <Switch
                  aria-labelledby="exit-participation-label"
                  checked={enabled}
                  disabled={busy || participation.fixed}
                  onCheckedChange={(on) => void run(() => setExitParticipation(client, !on))}
                />
              </TooltipTrigger>
              {participation.fixed && <TooltipContent>{t("relay.fixed")}</TooltipContent>}
            </Tooltip>
          </ItemActions>
        </Item>
        <Item>
          <ItemContent>
            <ItemTitle id="exit-hide-errors-label">{t("lending.hideErrors")}</ItemTitle>
            <ItemDescription>{t("lending.hideErrorsDescription")}</ItemDescription>
          </ItemContent>
          <ItemActions>
            <Switch
              aria-labelledby="exit-hide-errors-label"
              checked={participation.hideEngineErrors}
              disabled={busy}
              onCheckedChange={(on) => void run(() => setExitEngineErrors(client, on))}
            />
          </ItemActions>
        </Item>
        {grants.map((g) => {
          const end = grantEnd(g.expiresMs);
          const ended = Number(g.expiresMs) <= Date.now();
          return (
            <Item key={Array.from(g.id).join("-")}>
              <ItemContent>
                <ItemTitle>
                  <Masked value={g.label} />
                </ItemTitle>
                <ItemDescription>
                  {g.entries
                    .map(
                      (e) =>
                        entries.find((p) => p.key === `${e.agent}/${e.provider}`)?.label ??
                        `${e.agent} · ${e.provider || t("lending.own")}`,
                    )
                    .join(", ")}
                </ItemDescription>
                <ItemDescription>
                  {t("lending.usage", {
                    turns: g.turns,
                    input: g.inputTokens,
                    output: g.outputTokens,
                  })}
                </ItemDescription>
                <ItemDescription>
                  {t("cache.rewrite")}{" "}
                  <CacheRewrite hour={cacheSum(g.cacheHour)} day={cacheSum(g.cacheDay)} /> ·{" "}
                  {t("cache.written", { n: compact(Number(g.cacheWriteTokens)) })}
                </ItemDescription>
                <ItemDescription>
                  {t(
                    g.revoked
                      ? "lending.revoked"
                      : ended
                        ? "lending.expired"
                        : g.caller.length
                          ? "lending.active"
                          : "lending.pending",
                  )}{" "}
                  ·{" "}
                  {end === "none"
                    ? t("lending.noExpiry")
                    : t("lending.expires", {
                        date: end?.toLocaleDateString(getMessageLocale()) ?? "",
                      })}
                </ItemDescription>
              </ItemContent>
              <ItemActions>
                <Button
                  variant="outline"
                  disabled={busy || g.revoked || ended || !enabled}
                  onClick={() => {
                    setNever(end === "none");
                    setDays("30");
                    setError("");
                    setEditing(hex(g.id));
                  }}
                >
                  {t("lending.changeExpiry")}
                </Button>
                <Button
                  variant="outline"
                  disabled={busy || g.revoked || !enabled}
                  onClick={() => void run(() => revokeExitGrant(client, g.id))}
                >
                  {t("lending.revoke")}
                </Button>
              </ItemActions>
            </Item>
          );
        })}
        <Dialog open={edited !== undefined} onOpenChange={(next) => !next && setEditing(undefined)}>
          <DialogContent closeLabel={t("markdown.close")}>
            <DialogHeader>
              <DialogTitle>{t("lending.changeExpiry")}</DialogTitle>
            </DialogHeader>
            <FieldGroup>
              {expiryFields("lending-edit")}
              <Field>
                <Button
                  disabled={busy || chosen === null || !edited}
                  onClick={() =>
                    void run(async () => {
                      const end = expiryFrom(days, never);
                      if (!edited || end === null) return;
                      await setExitGrantExpiry(client, edited.id, end);
                      setEditing(undefined);
                    })
                  }
                >
                  {t("lending.save")}
                </Button>
              </Field>
              {error && <PrivateError>{error}</PrivateError>}
            </FieldGroup>
          </DialogContent>
        </Dialog>
        {enabled && entries.length > 0 && (
          <Dialog
            open={open}
            onOpenChange={(next) => {
              setOpen(next);
              if (next) {
                setLabel("");
                setSelected([]);
                setDays("7");
                setNever(false);
                setOffer("");
                setError("");
              }
            }}
          >
            <DialogTrigger render={<Item size="compact" render={<button type="button" />} />}>
              <ItemMedia variant="icon" className="text-muted-foreground">
                <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} />
              </ItemMedia>
              <ItemContent>
                <ItemTitle>{t("lending.create")}</ItemTitle>
              </ItemContent>
              <ItemMedia variant="icon" className="text-muted-foreground">
                <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} />
              </ItemMedia>
            </DialogTrigger>
            <DialogContent closeLabel={t("markdown.close")}>
              <DialogHeader>
                <DialogTitle>{t("lending.create")}</DialogTitle>
              </DialogHeader>
              <FieldGroup>
                <Field orientation="responsive">
                  <FieldLabel htmlFor="lending-label">{t("lending.label")}</FieldLabel>
                  <Input
                    id="lending-label"
                    type={masked ? "password" : "text"}
                    value={label}
                    maxLength={64}
                    placeholder={t("lending.labelPlaceholder")}
                    onChange={(e) => setLabel(e.target.value)}
                  />
                </Field>
                {entries.map((e) => (
                  <Field key={e.key} orientation="horizontal">
                    <Checkbox
                      id={`lending-${e.key}`}
                      checked={selected.includes(e.key)}
                      onCheckedChange={(on) =>
                        setSelected((now) =>
                          on ? [...now, e.key] : now.filter((k) => k !== e.key),
                        )
                      }
                    />
                    <FieldContent>
                      <FieldLabel htmlFor={`lending-${e.key}`}>{e.label}</FieldLabel>
                      {selected.includes(e.key) && e.global && (
                        <FieldDescription>{t("lending.global")}</FieldDescription>
                      )}
                    </FieldContent>
                  </Field>
                ))}
                {expiryFields("lending")}
                <Field>
                  <Button
                    disabled={busy || !label.trim() || !selected.length || chosen === null}
                    onClick={() =>
                      void run(async () => {
                        // Read when pressed: a no-expiry grant only by its own choice.
                        const end = expiryFrom(days, never);
                        if (end === null) return;
                        setOffer(
                          await createExitOffer(
                            client,
                            entries
                              .filter((e) => selected.includes(e.key))
                              .map((e) =>
                                create(ExitEntrySchema, { agent: e.agent, provider: e.provider }),
                              ),
                            end,
                            label.trim(),
                          ),
                        );
                      })
                    }
                  >
                    {t("lending.create")}
                  </Button>
                  <FieldDescription>{t("lending.offerExpiry")}</FieldDescription>
                </Field>
                {offer && (
                  <Field>
                    <FieldLabel htmlFor="lending-offer">{t("exits.offer")}</FieldLabel>
                    <Input id="lending-offer" value={masked ? "***" : offer} readOnly />
                    <CopyButton value={offer} />
                  </Field>
                )}
                {error && <PrivateError>{error}</PrivateError>}
              </FieldGroup>
            </DialogContent>
          </Dialog>
        )}
      </ItemGroup>
      {!open && !edited && error && <PrivateError>{error}</PrivateError>}
    </AgentAppProjectSection>
  );
}
