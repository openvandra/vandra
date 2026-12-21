import {
  BrowserIcon,
  ComputerIcon,
  Key01Icon,
  MoreHorizontalIcon,
  PencilEdit02Icon,
  PinIcon,
  Timer02Icon,
  UserRemove01Icon,
} from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Device } from "@vandra/app";
import type { ReactNode } from "react";
import { StatusMark } from "@/components/status-mark";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import styles from "../shared/BrandMark.module.css";
import { BrandMark } from "../shared/BrandMark.tsx";
import { Masked, useMasking } from "../shared/Masked.tsx";
import { copyPrivateText } from "../shared/masking.ts";
import { getMessageLocale, t } from "../shared/messages.ts";
import { NodeIcon } from "../shared/NodeIcon.tsx";
import { relative } from "./PastSessions.tsx";
import { lapsing, timeLeft } from "./temporary.ts";

const date = (ms: bigint) =>
  new Date(Number(ms)).toLocaleDateString(getMessageLocale(), { month: "short", day: "numeric" });

const until = (ms: bigint) =>
  new Date(Number(ms)).toLocaleString(getMessageLocale(), {
    month: "short",
    day: "numeric",
    hour: "numeric",
    minute: "2-digit",
  });

export function DeviceRows({
  devices,
  arrivals,
  ownKey,
  onRevoke,
  onKeep,
  onRename,
  manages = () => true,
  now = Date.now(),
  empty = t("devices.none"),
  route,
  told = () => undefined,
}: {
  devices: Device[];
  arrivals: Device[];
  ownKey: string;
  onRevoke: (key: string) => void;
  // onKeep, when this device may keep temporary ones, keeps the one with key.
  onKeep?: ((key: string) => void) | undefined;
  // onRename, when this device may rename others, renames the one with key.
  onRename?: ((key: string) => void) | undefined;
  // manages says whether this device may manage the device with key.
  manages?: (key: string) => boolean;
  now?: number;
  empty?: string;
  // route, if given, says how each device connects.
  route?: ((d: Device) => ReactNode) | undefined;
  // told, for a device that shares its name, is what tells it apart.
  told?: (d: Device) => string | undefined;
}) {
  const masked = useMasking();
  if (devices.length === 0) return <p className="text-muted-foreground text-sm">{empty}</p>;
  // A date only where access ends: when each paired is not worth a column.
  const dated = devices.some((d) => d.temporary || lapsing(d, now));
  return (
    <ItemGroup columns={(dated ? 4 : 3) + (route ? 1 : 0)}>
      {devices.map((d) => {
        // A desktop app goes by its Node's name.
        const name = (d.app && d.node) || d.name || (d.app ? t("devices.app") : d.key.slice(0, 12));
        return (
          <Item key={d.key} role="listitem" aria-label={masked ? undefined : name} size="compact">
            <ItemMedia variant="icon" className="text-muted-foreground">
              <NodeIcon os={d.os} fallback={d.app ? ComputerIcon : BrowserIcon} />
            </ItemMedia>
            <ItemContent className="min-w-0">
              <ItemTitle>
                <span className="min-w-0 truncate" title={masked ? undefined : d.key}>
                  <Masked value={name} />
                </span>
                {d.key === ownKey && (
                  <Badge variant="outline" className="shrink-0">
                    {t("devices.this")}
                  </Badge>
                )}
              </ItemTitle>
              {told(d) && <ItemDescription>{told(d)}</ItemDescription>}
            </ItemContent>
            {route && <ItemMeta className="min-w-0 max-sm:hidden">{route(d)}</ItemMeta>}
            <ItemMeta>
              {arrivals.some((device) => device.key === d.key) && (
                <span className={styles.arrival}>
                  <BrandMark state="open" size={32} />
                </span>
              )}
            </ItemMeta>
            <ItemMeta className="flex items-center justify-end gap-2">
              <StatusMark
                tone={d.online ? "success" : "neutral"}
                label={t(d.online ? "devices.online" : "devices.offline")}
              />
              {/* On a phone the mark alone says online: the word left
                  the name a few letters. */}
              {d.online ? (
                <span className="max-sm:hidden">{t("devices.online")}</span>
              ) : d.lastSeenMs > 0n ? (
                relative(Number(d.lastSeenMs))
              ) : (
                t("devices.offline")
              )}
            </ItemMeta>
            {dated && (
              <ItemMeta className="max-sm:hidden">
                {d.temporary ? (
                  <Tooltip>
                    <TooltipTrigger render={<span className="inline-flex items-center gap-1" />}>
                      <HugeiconsIcon icon={Timer02Icon} strokeWidth={2} className="size-3" />
                      {t("devices.left", { left: timeLeft(d.expiresMs, now) })}
                    </TooltipTrigger>
                    <TooltipContent>
                      {t("devices.until", { when: until(d.expiresMs) })}
                    </TooltipContent>
                  </Tooltip>
                ) : (
                  lapsing(d, now) && t("devices.accessExpires", { when: date(d.expiresMs) })
                )}
              </ItemMeta>
            )}
            <ItemActions>
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button
                      variant="ghost"
                      size="icon-sm"
                      className="touch-target relative"
                      aria-label={t("devices.more")}
                    />
                  }
                >
                  <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" sheetTitle={masked ? "***" : name}>
                  {d.temporary && onKeep && (
                    <>
                      <DropdownMenuItem onClick={() => onKeep(d.key)}>
                        <HugeiconsIcon icon={PinIcon} strokeWidth={2} />
                        {t("devices.keep")}
                      </DropdownMenuItem>
                      <DropdownMenuSeparator />
                    </>
                  )}
                  {onRename && !d.app && (
                    <DropdownMenuItem onClick={() => onRename(d.key)}>
                      <HugeiconsIcon icon={PencilEdit02Icon} strokeWidth={2} />
                      {t("devices.renameMenu")}
                    </DropdownMenuItem>
                  )}
                  <DropdownMenuItem onClick={() => void copyPrivateText(d.key)}>
                    <HugeiconsIcon icon={Key01Icon} strokeWidth={2} />
                    {t("devices.copyKey")}
                  </DropdownMenuItem>
                  {manages(d.key) && (
                    <DropdownMenuItem variant="destructive" onClick={() => onRevoke(d.key)}>
                      <HugeiconsIcon icon={UserRemove01Icon} strokeWidth={2} />
                      {t("devices.revokeMenu")}
                    </DropdownMenuItem>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
            </ItemActions>
          </Item>
        );
      })}
    </ItemGroup>
  );
}
