import type { Session } from "@vandra/app";
import {
  Icon,
  type IconName,
  Item,
  ItemContent,
  ItemGroup,
  ItemGroupLabel,
  ItemMedia,
  ItemMeta,
  ItemTitle,
  Popover,
  PopoverTitle,
  StatusMark,
  Text,
} from "agentui/native";
import { View } from "nsh";
import { Button as BaseButton } from "nsh/base";
import {
  backgroundWork,
  type WorkItem,
  workCount,
} from "../../../web/src/sessions/backgroundWork.ts";
import { sharedText } from "./messages.ts";
import { turnDuration } from "./turnTiming.ts";

// BackgroundWorkButton is the header's count of what the conversation has
// going besides its turn, opening to the list of it, as on web.
export function BackgroundWorkButton(props: { session?: Session; now: number }) {
  const work = () => (props.session ? backgroundWork(props.session) : undefined);
  const count = () => (work() ? workCount(work()!) : 0);
  const section = (label: string, items: WorkItem[], icon?: IconName) => (
    <If when={items.length > 0}>
      <ItemGroupLabel>{label}</ItemGroupLabel>
      <Each of={items} key={(item) => item.id}>
        {(item) => (
          <Item size="compact">
            <If when={icon && !item().uri}>
              <ItemMedia variant="icon">
                <Icon name={icon!} tone="muted" />
              </ItemMedia>
            </If>
            <ItemContent>
              <ItemTitle text={item().title || item().uri || item().id} />
            </ItemContent>
            <ItemMeta>
              {item().since !== undefined
                ? turnDuration(Math.max(0, props.now - item().since!))
                : ""}
            </ItemMeta>
          </Item>
        )}
      </Each>
    </If>
  );
  return (
    <If when={count() > 0}>
      <Popover
        side="bottom"
        align="end"
        trigger={
          <BaseButton
            accessibilityLabel={sharedText("work.label").replace("{n}", String(count()))}
            class="min-h-8 flex-row items-center gap-1 rounded-(--radius-md) px-2 hover:bg-muted"
          >
            <StatusMark tone="info" busy label={sharedText("work.busy")} />
            <Text size="sm">{String(count())}</Text>
          </BaseButton>
        }
      >
        <PopoverTitle>{sharedText("work.title")}</PopoverTitle>
        <View class="w-96 max-w-full">
          <ItemGroup columns={1}>
            {section(sharedText("work.subagents"), work()?.subagents ?? [], "Robot01")}
            {section(sharedText("work.waiting"), work()?.waiting ?? [])}
            {section(sharedText("work.commands"), work()?.commands ?? [], "CommandLine")}
          </ItemGroup>
        </View>
      </Popover>
    </If>
  );
}
