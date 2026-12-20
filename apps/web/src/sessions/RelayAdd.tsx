import {
  Add01Icon,
  CloudIcon,
  Copy01Icon,
  Link01Icon,
  ServerStack01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CodeBlock, CodeBlockContent } from "@/components/ui/code-block";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemLink,
  ItemMedia,
  ItemTitle,
} from "@/components/ui/item";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { copyPrivateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { RelayAddressForm } from "./RelayAddressForm.tsx";
import { type RelayWay, relayWays, SERVER_COMMAND } from "./relayWays.ts";
import { SetupStep, SetupSteps } from "./SetupSteps.tsx";

interface AddProps {
  urls: string[];
  disabled: boolean;
  cloudflare: boolean;
  // offered is an address an add-relay link brought, waiting to be added.
  offered?: string;
  save: (urls: string[]) => Promise<boolean>;
  onCloudflare: () => void;
}

const icons = { cloudflare: CloudIcon, server: ServerStack01Icon, address: Link01Icon };

// RelayWays lays out the ways to add a relay, a Network with none yet sees
// them on the page.
export function RelayWays(props: AddProps) {
  const [way, setWay] = useState<RelayWay | undefined>(props.offered ? "address" : undefined);
  return (
    <div className="grid gap-4">
      <WayList cloudflare={props.cloudflare} way={way} onPick={pick(props, setWay)} />
      {way && way !== "cloudflare" && <WayPanel way={way} {...props} />}
    </div>
  );
}

// RelayAddButton opens the same ways in a dialog, once the Network has a
// relay.
export function RelayAddButton(props: AddProps) {
  const [open, setOpen] = useState(Boolean(props.offered));
  const [way, setWay] = useState<RelayWay | undefined>(props.offered ? "address" : undefined);
  const close = () => {
    setOpen(false);
    setWay(undefined);
  };
  return (
    <>
      <Button
        variant="outline"
        className="justify-self-start"
        disabled={props.disabled}
        onClick={() => setOpen(true)}
      >
        <HugeiconsIcon icon={Add01Icon} strokeWidth={2} data-icon="inline-start" />
        {t("relay.addRelay")}
      </Button>
      <Dialog open={open} onOpenChange={(next) => !next && close()}>
        <DialogContent closeLabel={t("markdown.close")}>
          <DialogHeader>
            <DialogTitle>{t("relay.addRelay")}</DialogTitle>
          </DialogHeader>
          <WayList
            cloudflare={props.cloudflare}
            way={way}
            onPick={pick(
              {
                ...props,
                onCloudflare: () => {
                  close();
                  props.onCloudflare();
                },
              },
              setWay,
            )}
          />
          {way && way !== "cloudflare" && <WayPanel way={way} {...props} onAdded={close} />}
        </DialogContent>
      </Dialog>
    </>
  );
}

function pick(props: AddProps, setWay: (way: RelayWay) => void) {
  return (way: RelayWay) => (way === "cloudflare" ? props.onCloudflare() : setWay(way));
}

function WayList({
  cloudflare,
  way,
  onPick,
}: {
  cloudflare: boolean;
  way: RelayWay | undefined;
  onPick: (way: RelayWay) => void;
}) {
  return (
    <ItemGroup>
      {relayWays(cloudflare).map((option) => (
        <Item key={option} role="listitem" variant={option === way ? "muted" : "outline"} size="sm">
          <ItemMedia variant="icon">
            <HugeiconsIcon icon={icons[option]} strokeWidth={2} />
          </ItemMedia>
          <ItemContent>
            <ItemTitle>
              <ItemLink
                render={<button type="button" />}
                aria-pressed={option === way}
                onClick={() => onPick(option)}
              >
                {t(`relay.way.${option}`)}
              </ItemLink>
            </ItemTitle>
            <ItemDescription>{t(`relay.way.${option}.note`)}</ItemDescription>
          </ItemContent>
          {option === "cloudflare" && (
            <ItemActions>
              <Badge variant="secondary">{t("relay.recommended")}</Badge>
            </ItemActions>
          )}
        </Item>
      ))}
    </ItemGroup>
  );
}

function WayPanel({ way, ...props }: AddProps & { way: RelayWay; onAdded?: () => void }) {
  const form = (
    <RelayAddressForm
      urls={props.urls}
      disabled={props.disabled}
      initial={props.offered ?? ""}
      save={props.save}
      {...(props.onAdded ? { onAdded: props.onAdded } : {})}
    />
  );
  if (way === "address")
    return (
      <SetupSteps>
        <SetupStep n={1} title={t("relay.address.add")}>
          {form}
        </SetupStep>
      </SetupSteps>
    );
  return (
    <SetupSteps>
      <SetupStep n={1} title={t("relay.server.run")}>
        <ServerCommand />
      </SetupStep>
      <SetupStep n={2} title={t("relay.server.https")} />
      <SetupStep n={3} title={t("relay.server.add")}>
        {form}
      </SetupStep>
    </SetupSteps>
  );
}

// ServerCommand is what runs a relay on a server; its address, behind the
// server's HTTPS, is then added below it.
function ServerCommand() {
  const [copied, setCopied] = useState(false);
  return (
    <div className="flex items-center gap-2">
      <CodeBlock size="sm" className="min-w-0 flex-1">
        <CodeBlockContent>{SERVER_COMMAND}</CodeBlockContent>
      </CodeBlock>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant="ghost"
              size="icon-sm"
              aria-label={t("relay.copy")}
              onClick={() => void copyPrivateText(SERVER_COMMAND).then(() => setCopied(true))}
            />
          }
        >
          <HugeiconsIcon icon={Copy01Icon} strokeWidth={2} />
        </TooltipTrigger>
        <TooltipContent>{copied ? t("relay.copied") : t("relay.copy")}</TooltipContent>
      </Tooltip>
    </div>
  );
}
