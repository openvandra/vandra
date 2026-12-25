import { ArrowUp01Icon, Cancel01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { CloudflareStage, CloudflareState, type Relays } from "@vandra/app";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { AgentAppHeader } from "@/components/agent-app/agent-app";
import { AgentAppPage } from "@/components/agent-app/agent-app-project";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { Spinner } from "@/components/ui/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { rttText } from "../node/latency.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { CloudflareConnectDialog } from "./CloudflareConnectDialog.tsx";
import {
  cloudflareOffer,
  deploySteps,
  problemKey,
  type RelayOrigin,
  relayOrigin,
  workersDevBlocked,
} from "./cloudflare.ts";
import { networkBack } from "./devicesBack.ts";
import { RelayAddButton, RelayWays } from "./RelayAdd.tsx";
import { RelaySourceBadge, WorkerRemove } from "./RelayCloudflare.tsx";
import { MAX_RELAYS, moveUp, relayDuration, relayLink, sameRelay } from "./relays.ts";
import { addLayout } from "./relayWays.ts";
import { useRoute } from "./route.ts";
import { useRelays } from "./useRelays.ts";

// RelayPage lists the Network's relays and the ways to add one. A relay
// offered by an add-relay link waits in the address field until added by
// hand, or is marked if already there.
export function RelayPage({ client }: { client: Remote }) {
  const masked = useMasking();
  const { relays, error, busy, save, connect, disconnect, cancel } = useRelays(client);
  const [connecting, setConnecting] = useState(false);
  const offer = cloudflareOffer(relays);
  const deploy = workerStatus(relays);
  const route = useRoute();
  const knownItem = useRef<HTMLDivElement>(null);
  const urls = relays?.urls ?? [];
  const fixed = relays?.fixed ?? false;
  const disabled = fixed || busy || !relays;
  const offered = route.kind === "relays" && route.add ? relayLink(route.add) : undefined;
  const known = offered ? urls.find((saved) => sameRelay(saved, offered)) : undefined;
  useEffect(() => {
    if (known) knownItem.current?.scrollIntoView({ block: "nearest" });
  }, [known]);
  const layout = relays
    ? addLayout(urls.length + (offer.unlisted ? 1 : 0), MAX_RELAYS, fixed)
    : "none";
  const addProps = {
    urls,
    disabled,
    cloudflare: offer.connect,
    ...(offered && !known ? { offered } : {}),
    save,
    onCloudflare: () => setConnecting(true),
  };
  return (
    <>
      <AgentAppHeader />
      <AgentAppPage
        title={t("relay.title")}
        description={t("relay.description")}
        back={networkBack}
      >
        <div className="grid gap-4">
          <ItemGroup>
            {urls.map((url, index) => {
              const origin: RelayOrigin = relays ? relayOrigin(relays, index) : { kind: "manual" };
              const state = relays?.states.find((state) => state.url === url);
              const managed = origin.kind === "cloudflare" && origin.managed;
              const blocked = !!relays && workersDevBlocked(relays, url);
              const failed =
                blocked ||
                (!state?.connected && Boolean(state?.lastError)) ||
                (managed && deploy.failed);
              const status =
                managed && deploy.text
                  ? deploy.text
                  : blocked
                    ? t("relay.workersDevBlocked")
                    : state?.connected
                      ? [
                          t("relay.connected"),
                          relayDuration(state.sinceMs),
                          state.rttMs ? rttText(state.rttMs) : "",
                        ]
                          .filter(Boolean)
                          .join(" · ")
                      : privateText(state?.lastError ?? "", masked) || t("relay.connecting");
              return (
                <Item
                  key={url}
                  ref={url === known ? knownItem : undefined}
                  role="listitem"
                  variant={url === known ? "muted" : "default"}
                  size="sm"
                >
                  <ItemMedia>
                    <StatusMark
                      tone={state?.connected ? "success" : failed ? "destructive" : "neutral"}
                      label={status}
                    />
                  </ItemMedia>
                  <ItemContent className="min-w-0">
                    <ItemTitle className="break-all font-mono">{masked ? "***" : url}</ItemTitle>
                    <ItemDescription className={failed ? "text-destructive" : undefined}>
                      {status}
                    </ItemDescription>
                  </ItemContent>
                  <ItemActions>
                    <RelaySourceBadge origin={origin} />
                    {index > 0 && (
                      <FixedControl fixed={fixed}>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          disabled={disabled}
                          aria-label={t("relay.up", { url })}
                          onClick={() => {
                            if (!disabled) void save(moveUp(urls, index));
                          }}
                        >
                          <HugeiconsIcon icon={ArrowUp01Icon} strokeWidth={2} />
                        </Button>
                      </FixedControl>
                    )}
                    {managed ? (
                      <WorkerRemove
                        label={t("relay.remove", { url })}
                        disabled={disabled || deploy.deploying}
                        onRemove={(deleteWorker) => void disconnect(deleteWorker)}
                      />
                    ) : (
                      <FixedControl fixed={fixed}>
                        <Button
                          variant="ghost"
                          size="icon-sm"
                          disabled={disabled}
                          aria-label={t("relay.remove", { url })}
                          onClick={() => {
                            if (!disabled) void save(urls.filter((saved) => saved !== url));
                          }}
                        >
                          <HugeiconsIcon icon={Cancel01Icon} strokeWidth={2} />
                        </Button>
                      </FixedControl>
                    )}
                  </ItemActions>
                </Item>
              );
            })}
            {offer.pending && (
              <Item role="listitem" size="sm">
                <ItemMedia>
                  {deploy.deploying ? (
                    <Spinner />
                  ) : (
                    <StatusMark tone="destructive" label={deploy.text} />
                  )}
                </ItemMedia>
                <ItemContent className="min-w-0">
                  <ItemTitle>{t("cloudflare.worker")}</ItemTitle>
                  <ItemDescription className={deploy.failed ? "text-destructive" : undefined}>
                    {deploy.deploying ? deploy.step : deploy.text}
                  </ItemDescription>
                </ItemContent>
                <ItemActions>
                  {deploy.failed && (
                    <Button variant="ghost" size="sm" disabled={busy} onClick={() => void cancel()}>
                      {t("cloudflare.dismiss")}
                    </Button>
                  )}
                  {deploy.failed && offer.connect && (
                    <Button variant="outline" size="sm" onClick={() => setConnecting(true)}>
                      {t("cloudflare.retry")}
                    </Button>
                  )}
                  {deploy.deploying && (
                    <Button
                      variant="outline"
                      size="sm"
                      disabled={busy}
                      onClick={() => void cancel()}
                    >
                      {t("cloudflare.cancel")}
                    </Button>
                  )}
                </ItemActions>
              </Item>
            )}
            {offer.unlisted && (
              <Item role="listitem" size="sm">
                <ItemMedia>
                  <StatusMark
                    tone={deploy.failed ? "destructive" : "neutral"}
                    label={deploy.text || t("cloudflare.worker")}
                  />
                </ItemMedia>
                <ItemContent className="min-w-0">
                  <ItemTitle>{t("cloudflare.worker")}</ItemTitle>
                  {deploy.text && (
                    <ItemDescription className={deploy.failed ? "text-destructive" : undefined}>
                      {deploy.text}
                    </ItemDescription>
                  )}
                </ItemContent>
                <ItemActions>
                  <RelaySourceBadge origin={{ kind: "cloudflare", managed: true }} />
                  <WorkerRemove
                    label={t("cloudflare.worker")}
                    disabled={busy}
                    onRemove={(deleteWorker) => void disconnect(deleteWorker)}
                  />
                </ItemActions>
              </Item>
            )}
          </ItemGroup>
          {layout === "ways" && <RelayWays {...addProps} />}
          {layout === "button" && <RelayAddButton {...addProps} />}
          {error && !connecting && <PrivateError>{error}</PrivateError>}
        </div>
        <CloudflareConnectDialog
          open={connecting}
          relays={relays}
          error={error}
          connect={connect}
          onClose={() => setConnecting(false)}
        />
      </AgentAppPage>
    </>
  );
}

function FixedControl({ fixed, children }: { fixed: boolean; children: ReactNode }) {
  if (!fixed) return children;
  return (
    <Tooltip>
      <TooltipTrigger render={<span className="inline-flex min-w-0" />}>{children}</TooltipTrigger>
      <TooltipContent>{t("relay.fixed")}</TooltipContent>
    </Tooltip>
  );
}

// workerStatus is this Node's deploy of its Worker, as a row shows it.
function workerStatus(relays: Relays | undefined) {
  const cf = relays?.cloudflare;
  const deploying = cf?.state === CloudflareState.DEPLOYING;
  const failed = cf?.state === CloudflareState.FAILED;
  // A failure, or what to know of a Worker deployed, as one this machine
  // does not reach.
  const text = deploying
    ? t("cloudflare.deploying")
    : cf?.problem
      ? t(problemKey(cf.problem, cf.stage))
      : "";
  // The stage under way, as the connect dialog lists it.
  const now = deploySteps(cf?.stage ?? CloudflareStage.UNSPECIFIED).find((s) => s.at === "now");
  const step = now ? t(now.key) : t("cloudflare.deployingNote");
  return { deploying, failed, text, step };
}
