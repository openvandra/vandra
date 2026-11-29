import { ArrowRight01Icon, PlusSignIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { Item, ItemContent, ItemMedia, ItemMeta, ItemTitle } from "@/components/ui/item";
import { t } from "../shared/messages.ts";
import { routeHref } from "./route.ts";

// InviteRow leads to pairing another device through this machine.
export function InviteRow({ node }: { node?: string }) {
  return (
    <Item
      size="compact"
      render={<a href={routeHref({ kind: "devices", page: "pair", ...(node ? { node } : {}) })} />}
    >
      <ItemMedia variant="icon" className="text-muted-foreground">
        <HugeiconsIcon icon={PlusSignIcon} strokeWidth={2} />
      </ItemMedia>
      <ItemContent>
        <ItemTitle>{t("machine.invite")}</ItemTitle>
      </ItemContent>
      <ItemMeta>{t("machine.inviteCode")}</ItemMeta>
      <ItemMedia variant="icon" className="text-muted-foreground">
        <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} />
      </ItemMedia>
    </Item>
  );
}
