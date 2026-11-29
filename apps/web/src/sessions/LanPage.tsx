import type { Remote } from "@bowl42/keywire/state";
import { decodeLan, LAN, setLan } from "@vandra/app";
import { useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { CopyButton } from "@/components/copy-button";
import { Field, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Item, ItemActions, ItemContent, ItemGroup, ItemLink } from "@/components/ui/item";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useCollection } from "../node/hooks.ts";
import { t } from "../shared/messages.ts";
import { FieldsSkeleton } from "../shared/Skeletons.tsx";
import { devicesBack } from "./devicesBack.ts";
import type { Route } from "./route.ts";

export function LanPage({
  client,
  back,
  backLabel,
}: {
  client: Remote;
  back: Route;
  backLabel?: string | undefined;
}) {
  const rows = useCollection(client, LAN);
  const row = rows?.find((r) => r.id === LAN);
  const lan = row && decodeLan(row.data);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const fixed = lan?.fixed ?? false;
  const change = async (enabled: boolean) => {
    if (busy || fixed) return;
    setBusy(true);
    setError("");
    try {
      await setLan(client, enabled);
    } catch (e) {
      setError(t("lan.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  const toggle = (
    <Switch
      id="lan-enabled"
      aria-label={t("lan.title")}
      checked={lan?.enabled ?? false}
      disabled={busy || fixed}
      onCheckedChange={(checked) => void change(checked)}
    />
  );
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage title={t("lan.title")} back={devicesBack(back, backLabel)}>
        {rows === undefined ? (
          <FieldsSkeleton />
        ) : (
          <div className="grid gap-4">
            <FieldGroup>
              <Field orientation="responsive">
                <FieldLabel htmlFor="lan-enabled">{t("lan.title")}</FieldLabel>
                <div className="flex">
                  {fixed ? (
                    <Tooltip>
                      <TooltipTrigger render={<span className="inline-flex" />}>
                        {toggle}
                      </TooltipTrigger>
                      <TooltipContent>{t("lan.fixed")}</TooltipContent>
                    </Tooltip>
                  ) : (
                    toggle
                  )}
                </div>
              </Field>
            </FieldGroup>
            <ItemGroup id="lan-urls" aria-label={t("lan.addresses")}>
              {(lan?.urls ?? []).map((url) => (
                <Item key={url} role="listitem" size="compact">
                  {/* Not a title, which is one line: an IPv6 address
                      ran past a phone's edge. It breaks anywhere. */}
                  <ItemContent className="min-w-0 py-2">
                    <ItemLink
                      href={url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="break-all font-mono text-xs"
                    >
                      {url}
                    </ItemLink>
                  </ItemContent>
                  <ItemActions>
                    <CopyButton
                      value={url}
                      size="icon-xs"
                      labels={{
                        copy: t("lan.copy"),
                        copied: t("devices.copied"),
                        failed: t("devices.copyFailed"),
                      }}
                    />
                  </ItemActions>
                </Item>
              ))}
            </ItemGroup>
            {(lan?.error || error) && <FieldError>{lan?.error || error}</FieldError>}
          </div>
        )}
      </AgentAppPage>
    </>
  );
}
