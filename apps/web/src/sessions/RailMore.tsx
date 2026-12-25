import { MoreHorizontalIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote } from "@openvandra/keywire/state";
import { useState, useSyncExternalStore } from "react";
import {
  AgentAppRailItem,
  AgentAppRailLabel,
  railItem,
} from "@/components/agent-app/agent-app-rail";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { SidebarMenuButton } from "@/components/ui/sidebar";
import type { Scheme } from "../shared/colorScheme.ts";
import { enterSends } from "../shared/enterKey.ts";
import { colorScheme } from "../shared/theme.ts";
import { useMessages } from "../shared/useMessages.ts";
import { PhoneInviteDialog } from "./PhoneInvite.tsx";
import { useEnterSends } from "./useEnterSends.ts";

const schemes: Scheme[] = ["system", "light", "dark"];

// RailMore keeps device preferences available while a conversation is open.
export function RailMore({ invite, bar = false }: { invite?: Remote | undefined; bar?: boolean }) {
  const t = useMessages();
  const scheme = useSyncExternalStore(colorScheme.subscribe, () => colorScheme.scheme);
  const sends = useEnterSends();
  const [phone, setPhone] = useState(false);
  const icon = <HugeiconsIcon icon={MoreHorizontalIcon} strokeWidth={2} />;
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            bar ? (
              <AgentAppRailItem closeSidebarOnClick={false} icon={icon} label={t("rail.more")} />
            ) : (
              <SidebarMenuButton
                aria-label={t("rail.more")}
                title={t("rail.more")}
                className={`${railItem} pointer-fine:hidden`}
              />
            )
          }
        >
          {bar ? undefined : (
            <>
              {icon}
              <AgentAppRailLabel>{t("rail.more")}</AgentAppRailLabel>
            </>
          )}
        </DropdownMenuTrigger>
        <DropdownMenuContent side="top" align="end">
          {bar && (
            <>
              <DropdownMenuGroup>
                <DropdownMenuLabel>{t("scheme.title")}</DropdownMenuLabel>
                <DropdownMenuRadioGroup
                  value={scheme}
                  onValueChange={(value: Scheme) => colorScheme.set(value)}
                >
                  {schemes.map((s) => (
                    <DropdownMenuRadioItem key={s} value={s}>
                      {t(`scheme.option.${s}`)}
                    </DropdownMenuRadioItem>
                  ))}
                </DropdownMenuRadioGroup>
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
            </>
          )}
          <DropdownMenuCheckboxItem checked={sends} onCheckedChange={(on) => enterSends.set(on)}>
            {t("enter.sends")}
          </DropdownMenuCheckboxItem>
          {bar && invite && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem onClick={() => setPhone(true)}>
                {t("devices.connectPhone")}
              </DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      {bar && invite && <PhoneInviteDialog client={invite} open={phone} onOpenChange={setPhone} />}
    </>
  );
}
