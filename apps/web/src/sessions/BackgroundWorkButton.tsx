import { CommandLineIcon, HourglassIcon, Robot01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { WatchView } from "@vandra/app";
import { type ReactNode, useEffect, useState } from "react";
import { StatusMark } from "@/components/status-mark";
import { Button } from "@/components/ui/button";
import {
  Item,
  ItemActions,
  ItemContent,
  ItemDescription,
  ItemGroup,
  ItemGroupLabel,
  ItemMedia,
  ItemMeta,
  ItemTitle,
} from "@/components/ui/item";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { t } from "../shared/messages.ts";
import type { BackgroundWork as Work, WorkItem } from "./backgroundWork.ts";
import { workCount } from "./backgroundWork.ts";
import { SentMention } from "./SentMention.tsx";
import { duration } from "./turns.ts";
import { watchResultLabel } from "./watchMessage.ts";

// BackgroundWork is the header's count of what the conversation has going
// besides its turn, opening to the list of it. A subagent of the agent's
// own opens, with onSubagent, where its call shows what it did; a command,
// with onCommand, to what it prints.
export function BackgroundWorkButton({
  work,
  onSubagent,
  onCommand,
  watches,
  onUnwatch,
}: {
  work: Work;
  watches: WatchView[];
  onUnwatch: (id: string) => Promise<void>;
  onSubagent?: (call: string) => void;
  onCommand?: ((item: WorkItem) => void) | undefined;
}) {
  const n = workCount(work) + watches.length;
  const now = useNow(n > 0);
  const [open, setOpen] = useState(false);
  if (n === 0) return null;
  const busy = t("work.busy");
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            variant="ghost"
            size="sm"
            className="relative touch-target"
            aria-label={t("work.label", { n })}
          />
        }
      >
        <StatusMark tone="info" busy label={busy} />
        {n}
      </PopoverTrigger>
      <PopoverContent align="end" sheetTitle={t("work.title")} className="w-96">
        <ItemGroup columns={1}>
          <Section
            label={t("work.subagents")}
            items={work.subagents}
            icon={Robot01Icon}
            now={now}
            {...(onSubagent
              ? {
                  onOpen: (id: string) => {
                    setOpen(false);
                    onSubagent(id);
                  },
                }
              : {})}
          />
          <Section label={t("work.waiting")} items={work.waiting} now={now} />
          <Section
            label={t("work.commands")}
            items={work.commands}
            icon={CommandLineIcon}
            now={now}
            mono
            {...(onCommand
              ? {
                  onOpen: (id: string) => {
                    const item = work.commands.find((c) => c.id === id);
                    if (!item) return;
                    setOpen(false);
                    onCommand(item);
                  },
                }
              : {})}
          />
          {watches.length > 0 && (
            <>
              <ItemGroupLabel>{t("watch.title")}</ItemGroupLabel>
              {watches.map((watch) => (
                <WatchRow key={watch.id} watch={watch} now={now} onCancel={onUnwatch} />
              ))}
            </>
          )}
        </ItemGroup>
      </PopoverContent>
    </Popover>
  );
}

function WatchRow({
  watch,
  now,
  onCancel,
}: {
  watch: WatchView;
  now: number;
  onCancel: (id: string) => Promise<void>;
}) {
  const [pending, setPending] = useState(false);
  const cancel = async () => {
    setPending(true);
    try {
      await onCancel(watch.id);
    } finally {
      setPending(false);
    }
  };
  return (
    <Item size="compact">
      <ItemMedia variant="icon" className="text-muted-foreground">
        <HugeiconsIcon icon={HourglassIcon} strokeWidth={2} />
      </ItemMedia>
      <ItemContent>
        <ItemTitle className="truncate">{watch.name}</ItemTitle>
        <ItemDescription>
          {watch.newSession && <>{t("watch.newSession")} · </>}
          {watch.running
            ? t("watch.running")
            : watch.nextMs > 0n
              ? t("watch.next", { time: duration(Math.max(0, Number(watch.nextMs) - now)) })
              : null}
          {watch.lastResult && (
            <>
              {" · "}
              {watch.newSession && watch.lastResult === "matched"
                ? t("watch.started")
                : watchResultLabel(watch.lastResult)}
              {watch.lastExit !== undefined && ` · ${t("watch.exit", { code: watch.lastExit })}`}
            </>
          )}
        </ItemDescription>
        {watch.attention && <ItemDescription>{watch.attention}</ItemDescription>}
      </ItemContent>
      <ItemActions>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          aria-label={t("watch.cancelName", { name: watch.name })}
          disabled={pending}
          onClick={() => void cancel()}
        >
          {t("watch.cancel")}
        </Button>
      </ItemActions>
    </Item>
  );
}

function Section({
  label,
  items,
  icon,
  now,
  mono = false,
  onOpen,
}: {
  label: string;
  items: WorkItem[];
  icon?: typeof Robot01Icon;
  now: number;
  mono?: boolean;
  // onOpen opens an item that is no session, by its id.
  onOpen?: (id: string) => void;
}) {
  if (items.length === 0) return null;
  return (
    <>
      <ItemGroupLabel>{label}</ItemGroupLabel>
      {items.map((item) => (
        <Item
          key={item.id}
          size="compact"
          {...(onOpen && !item.uri
            ? {
                render: <button type="button" onClick={() => onOpen(item.id)} />,
                className: "w-full text-start hover:bg-muted",
              }
            : {})}
        >
          {!item.uri && icon && (
            <ItemMedia variant="icon" className="text-muted-foreground">
              <HugeiconsIcon icon={icon} strokeWidth={2} />
            </ItemMedia>
          )}
          <ItemContent>
            <ItemTitle className={mono ? "font-mono" : undefined}>{title(item)}</ItemTitle>
          </ItemContent>
          <ItemMeta>
            {item.since !== undefined ? duration(Math.max(0, now - item.since)) : ""}
          </ItemMeta>
        </Item>
      ))}
    </>
  );
}

// title is a session's chip, which opens it, or the item's own words.
const title = (item: WorkItem): ReactNode =>
  item.uri ? (
    <SentMention id={item.uri} label={item.title} />
  ) : (
    <span className="truncate">{item.title}</span>
  );

// useNow is the time, a second on each second while on.
export function useNow(on: boolean): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return;
    const timer = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [on]);
  return now;
}
