import { CommandLineIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import { AgentAppProjectSection } from "@/components/agent-app/agent-app-project";
import {
  Item,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { dateTimeFormat } from "../shared/format.ts";
import { MaskedText, useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { portLabel, type RunningCommand } from "./runningCommands.ts";

const started = dateTimeFormat({
  month: "short",
  day: "numeric",
  hour: "numeric",
  minute: "2-digit",
});

export function RunningCommandRows({
  rows,
  onOpen,
}: {
  rows: RunningCommand[];
  onOpen: (command: RunningCommand) => void;
}) {
  const masked = useMasking();
  if (!rows.length) return null;
  return (
    <AgentAppProjectSection title={t("work.backgroundCommands")}>
      <ItemGroup columns={1}>
        {rows.map((c) => (
          <Item
            key={`${c.session}:${c.task}`}
            size="compact"
            render={<button type="button" onClick={() => onOpen(c)} />}
            className="w-full text-start hover:bg-muted"
          >
            <ItemMedia variant="icon" className="text-muted-foreground">
              <HugeiconsIcon icon={CommandLineIcon} strokeWidth={2} />
            </ItemMedia>
            <ItemContent className="min-w-0">
              <ItemTitle className="font-mono">
                <span className="truncate" title={masked ? undefined : c.title}>
                  {privateText(c.title, masked)}
                </span>
              </ItemTitle>
              <ItemDescription className="truncate" title={masked ? undefined : c.cwd}>
                {c.ports.length > 0 && `${portLabel(c.ports)} · `}
                <MaskedText value={c.cwd} /> · <MaskedText value={c.conversation} />
              </ItemDescription>
            </ItemContent>
            <ItemMeta>{c.since ? started(c.since) : null}</ItemMeta>
          </Item>
        ))}
      </ItemGroup>
    </AgentAppProjectSection>
  );
}
