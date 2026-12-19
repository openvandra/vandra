import type { Remote } from "@bowl42/keywire/state";
import { decodeLan, LAN, setLan, setLanApi } from "@vandra/app";
import { useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Item, ItemActions, ItemContent, ItemGroup, ItemLink } from "@/components/ui/item";
import { Switch } from "@/components/ui/switch";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useCollection } from "../node/hooks.ts";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { t } from "../shared/messages.ts";
import { PrivateCopy as CopyButton } from "../shared/PrivateCopy.tsx";
import { PrivateError as FieldError } from "../shared/PrivateError.tsx";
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
  const masked = useMasking();
  const rows = useCollection(client, LAN);
  const row = rows?.find((r) => r.id === LAN);
  const lan = row && decodeLan(row.data);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const change = async (set: typeof setLan, enabled: boolean) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      await set(client, enabled);
    } catch (e) {
      setError(t("lan.failed", { error: e instanceof Error ? e.message : String(e) }));
    } finally {
      setBusy(false);
    }
  };
  // toggle is a setting's switch; one fixed when the Node started says so.
  const toggle = (
    id: string,
    label: string,
    checked: boolean,
    fixed: boolean,
    set: typeof setLan,
  ) => {
    const control = (
      <Switch
        id={id}
        aria-label={label}
        checked={checked}
        disabled={busy || fixed}
        onCheckedChange={(on) => void change(set, on)}
      />
    );
    return (
      <div className="flex">
        {fixed ? (
          <Tooltip>
            <TooltipTrigger render={<span className="inline-flex" />}>{control}</TooltipTrigger>
            <TooltipContent>{t("lan.fixed")}</TooltipContent>
          </Tooltip>
        ) : (
          control
        )}
      </div>
    );
  };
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
                {toggle(
                  "lan-enabled",
                  t("lan.title"),
                  lan?.enabled ?? false,
                  lan?.fixed ?? false,
                  setLan,
                )}
              </Field>
              <Field orientation="responsive">
                <FieldContent>
                  <FieldLabel htmlFor="lan-api">{t("lan.api")}</FieldLabel>
                  <FieldDescription>{t("lan.apiWarning")}</FieldDescription>
                </FieldContent>
                {toggle(
                  "lan-api",
                  t("lan.api"),
                  lan?.api ?? false,
                  lan?.apiFixed ?? false,
                  setLanApi,
                )}
              </Field>
            </FieldGroup>
            <ItemGroup id="lan-urls" aria-label={t("lan.addresses")}>
              {(lan?.urls ?? []).map((url) => (
                <Item key={url} role="listitem" size="compact">
                  {/* Not a title, which is one line: an IPv6 address
                      ran past a phone's edge. It breaks anywhere. */}
                  <ItemContent className="min-w-0 py-2">
                    {masked ? (
                      <Masked value={url} />
                    ) : (
                      <ItemLink
                        href={url}
                        target="_blank"
                        rel="noopener noreferrer"
                        className="break-all font-mono text-xs"
                      >
                        {url}
                      </ItemLink>
                    )}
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
