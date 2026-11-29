import { Share01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { createContext, type ReactNode, use } from "react";
import { AgentAppDock } from "@/components/agent-app/agent-app";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Marker, MarkerContent } from "@/components/ui/marker";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { t } from "../shared/messages.ts";
export type ShareSelection = {
  active: boolean;
  available: Set<string>;
  fromOnly?: boolean;
  selected: string[];
  full: boolean;
  first?: string;
  last?: string;
  toggle: (id: string) => void;
  start: (id: string) => void;
  from: (id: string) => void;
};
export const ShareSelectionContext = createContext<ShareSelection | undefined>(undefined);
export function SelectionMessage({
  id,
  children,
  user = false,
}: {
  id: string;
  children: ReactNode;
  user?: boolean;
}) {
  const selection = use(ShareSelectionContext);
  if (!selection?.active || !selection.available.has(id) || (selection.fromOnly && !user))
    return children;
  return (
    <div className="grid gap-2">
      {selection.first === id && (
        <Marker>
          <MarkerContent>{t("share.rangeStart")}</MarkerContent>
        </Marker>
      )}
      <div className="flex min-w-0 items-start gap-3">
        <Checkbox
          disabled={selection.full && !selection.selected.includes(id)}
          aria-label={t("share.select")}
          checked={selection.selected.includes(id)}
          onCheckedChange={() => selection.toggle(id)}
        />
        <div className="min-w-0 flex-1">{children}</div>
      </div>
      {selection.last === id && (
        <Marker>
          <MarkerContent>{t("share.rangeEnd")}</MarkerContent>
        </Marker>
      )}
    </div>
  );
}
export function ShareSelectionBar({
  count,
  mode,
  onMode,
  onShare,
  onCancel,
}: {
  count: number;
  mode: "range" | "pick";
  onMode: (mode: "range" | "pick") => void;
  onShare: () => void;
  onCancel: () => void;
}) {
  return (
    <AgentAppDock>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm tabular-nums" role="status">
          {t("share.selected", { n: String(count) })}
        </span>
        <ToggleGroup
          size="sm"
          variant="outline"
          spacing={0}
          value={[mode]}
          onValueChange={(value: string[]) => {
            const next = value[0];
            if (next === "range" || next === "pick") onMode(next);
          }}
        >
          <ToggleGroupItem value="range">{t("share.range")}</ToggleGroupItem>
          <ToggleGroupItem value="pick" disabled={count > 512}>
            {t("share.pick")}
          </ToggleGroupItem>
        </ToggleGroup>
        <Button variant="ghost" size="sm" onClick={onCancel}>
          {t("dialog.cancel")}
        </Button>
        <Button
          className="ms-auto"
          size="sm"
          disabled={!count || (mode === "pick" && count > 512)}
          onClick={onShare}
        >
          <HugeiconsIcon icon={Share01Icon} strokeWidth={2} />
          {t("share.action")}
        </Button>
      </div>
    </AgentAppDock>
  );
}
