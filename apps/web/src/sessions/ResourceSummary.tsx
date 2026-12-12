import type { Remote, Row } from "@bowl42/keywire/state";
import { ArrowDown01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { decodeMachineResources, RESOURCES } from "@vandra/app";
import { Fact, FactList } from "@/components/stat";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { useCollection } from "../node/hooks.ts";
import { dateTimeFormat, formatNumber } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { memoryText } from "./agentProcess.ts";
import { headroom, memoryLows } from "./machineResources.ts";

const clock = dateTimeFormat({ hour: "2-digit", minute: "2-digit" });

export function memoryIndicator(row: Row | undefined) {
  if (!row) return;
  const r = decodeMachineResources(row.data);
  const level = headroom(r);
  if (level && r.availableBytes !== undefined)
    return t(level, { memory: memoryText(r.availableBytes) });
}

export function ResourceSummary({
  client,
  expanded = false,
}: {
  client: Remote;
  expanded?: boolean;
}) {
  const row = useCollection(client, RESOURCES)?.[0];
  if (!row) return null;
  const r = decodeMachineResources(row.data);
  const lows = memoryLows(r);
  return (
    <Collapsible defaultOpen={expanded}>
      <CollapsibleTrigger className="group flex items-center gap-2 text-2sm">
        {memoryIndicator(row) ?? t("resources.title")}
        <HugeiconsIcon
          icon={ArrowDown01Icon}
          strokeWidth={2}
          className="size-4 group-data-panel-open:rotate-180"
        />
      </CollapsibleTrigger>
      <CollapsibleContent className="flex flex-col gap-3 pt-3">
        <FactList>
          {r.totalBytes !== undefined && (
            <Fact label={t("resources.total")}>{memoryText(r.totalBytes)}</Fact>
          )}
          {r.compressedBytes !== undefined && (
            <Fact label={t("resources.compressed")}>{memoryText(r.compressedBytes)}</Fact>
          )}
          {r.swapUsedBytes !== undefined && (
            <Fact label={t("resources.swap")}>{memoryText(r.swapUsedBytes)}</Fact>
          )}
          {r.loadOneMinute !== undefined && (
            <Fact label={t("resources.load")}>
              {formatNumber(r.loadOneMinute)} / {formatNumber(r.cores)}
            </Fact>
          )}
          {r.diskFreeBytes !== undefined && (
            <Fact label={t("resources.disk")}>{memoryText(r.diskFreeBytes)}</Fact>
          )}
        </FactList>
        {lows.size > 0 && (
          <>
            <p className="text-xs text-muted-foreground">{t("resources.history")}</p>
            <FactList>
              {[...lows].map(([time, bytes]) => (
                <Fact key={time} label={clock(time)}>
                  {memoryText(bytes)}
                </Fact>
              ))}
            </FactList>
          </>
        )}
        {headroom(r) && <p className="text-xs text-muted-foreground">{t("resources.bands")}</p>}
      </CollapsibleContent>
    </Collapsible>
  );
}
