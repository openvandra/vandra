import { Folder01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { useSidebar } from "@/components/ui/sidebar";
import { t } from "../shared/messages.ts";

// OpenProjectItem, in a sidebar project's menu, opens its page; on a phone
// the sidebar is a sheet over it, which closes.
export function OpenProjectItem({ href }: { href: string }) {
  const { setOpenMobile } = useSidebar();
  return (
    <DropdownMenuItem render={<a href={href} />} onClick={() => setOpenMobile(false)}>
      <HugeiconsIcon icon={Folder01Icon} strokeWidth={2} />
      {t("project.open")}
    </DropdownMenuItem>
  );
}
