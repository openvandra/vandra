import { ArrowDown01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Remote, Row } from "@openvandra/keywire/state";
import { API, command, decodeMachineResources, MEMORY_POLICY, RESOURCES } from "@vandra/app";
import { useId, useState } from "react";
import { Fact, FactList } from "@/components/stat";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { FieldLabel } from "@/components/ui/field";
import { Switch } from "@/components/ui/switch";
import { useCollection } from "../node/hooks.ts";
import { dateTimeFormat, formatNumber } from "../shared/format.ts";
import { t } from "../shared/messages.ts";
import { PrivateError } from "../shared/PrivateError.tsx";
import { memoryText } from "./agentProcess.ts";
import { memoryLows, memoryStatus } from "./machineResources.ts";

const clock = dateTimeFormat({ hour: "2-digit", minute: "2-digit" });

export function memoryIndicator(row: Row | undefined) {
  if (!row) return;
  const r = decodeMachineResources(row.data);
  const memory = memoryStatus(r);
  if (memory) return t(memory.level, { memory: memoryText(memory.bytes) });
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
  const supported = !!memoryStatus(r) || (!!r.totalBytes && r.swapUsedBytes !== undefined);
  const { cgroupLimitBytes, cgroupAvailableBytes } = r;
  const group = cgroupLimitBytes !== undefined && cgroupAvailableBytes !== undefined;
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
          {r.availableBytes !== undefined && (group || r.rapidSwapGrowthBytes !== undefined) && (
            <Fact label={t("resources.hostAvailable")}>{memoryText(r.availableBytes)}</Fact>
          )}
          {group && (
            <>
              <Fact label={t("resources.groupLimit")}>{memoryText(cgroupLimitBytes)}</Fact>
              <Fact label={t("resources.groupAvailable")}>{memoryText(cgroupAvailableBytes)}</Fact>
            </>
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
        {supported && <p className="text-xs text-muted-foreground">{t("resources.bands")}</p>}
        {expanded && <MemoryPolicySetting client={client} supported={supported} />}
      </CollapsibleContent>
    </Collapsible>
  );
}

function MemoryPolicySetting({ client, supported }: { client: Remote; supported: boolean }) {
  const rows = useCollection(client, MEMORY_POLICY);
  const id = useId();
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  // Only enabled policies have a row. Allow turning one off even if
  // memory measurements became unavailable.
  const enabled = rows?.some((row) => row.id === "machine") ?? false;
  if (!rows || (!supported && !enabled)) return null;
  async function change(holdTurns: boolean) {
    setSaving(true);
    setFailed(false);
    try {
      await command(client, API.nodeSetMemoryPolicy, { holdTurns });
    } catch {
      setFailed(true);
    } finally {
      setSaving(false);
    }
  }
  return (
    <>
      <FieldLabel htmlFor={id}>
        <Switch
          id={id}
          checked={enabled}
          disabled={saving}
          onCheckedChange={(hold) => void change(hold)}
        />
        {t("resources.hold")}
      </FieldLabel>
      {failed && <PrivateError>{t("resources.failed")}</PrivateError>}
    </>
  );
}
