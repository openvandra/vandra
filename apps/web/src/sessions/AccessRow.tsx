import { ArrowRight01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { ComponentProps } from "react";
import { SkeletonLines } from "@/components/skeleton-layouts";
import { StatusMark, type StatusTone } from "@/components/status-mark";
import { Item, ItemContent, ItemMedia, ItemMeta, ItemTitle } from "@/components/ui/item";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { Pending } from "../shared/Pending.tsx";
import { type Route, routeHref } from "./route.ts";

export function AccessRow({
  icon,
  title,
  value,
  tone,
  status,
  route,
}: {
  icon: ComponentProps<typeof HugeiconsIcon>["icon"];
  title: string;
  // value is undefined until the Node has told it.
  value: string | undefined;
  tone: StatusTone;
  status?: string | undefined;
  route: (Extract<Route, { kind: "devices" }> & { page: "lan" | "https" }) | { kind: "relays" };
}) {
  const masked = useMasking();
  const heading = `${route.kind === "relays" ? "relays" : route.page}-heading`;
  return (
    <Item size="compact" render={<a href={routeHref(route)} aria-labelledby={heading} />}>
      <ItemMedia variant="icon" className="text-muted-foreground">
        <HugeiconsIcon icon={icon} strokeWidth={2} />
      </ItemMedia>
      <ItemContent>
        <ItemTitle id={heading}>{title}</ItemTitle>
      </ItemContent>
      <ItemMeta className="flex min-w-0 items-center gap-1">
        {value === undefined ? (
          <Pending>
            <SkeletonLines widths={["w-16"]} />
          </Pending>
        ) : (
          <>
            <StatusMark tone={tone} label={privateText(status ?? value, masked)} />
            <span role="status" className="truncate">
              {masked ? "***" : value}
            </span>
          </>
        )}
      </ItemMeta>
      <ItemMedia variant="icon" className="text-muted-foreground">
        <HugeiconsIcon icon={ArrowRight01Icon} strokeWidth={2} />
      </ItemMedia>
    </Item>
  );
}
