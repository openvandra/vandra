import { Badge } from "@/components/ui/badge";
import { t } from "../shared/messages.ts";

export function GuestName({ name, anonymous }: { name: string; anonymous: boolean }) {
  return (
    <span className="inline-flex min-w-0 max-w-full items-center gap-1 align-middle">
      <bdi className="truncate">{name}</bdi>
      {anonymous && <Badge variant="outline">{t("guest.anonymous")}</Badge>}
    </span>
  );
}
