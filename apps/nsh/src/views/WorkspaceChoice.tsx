import {
  ComposerSelect,
  ComposerSelectContent,
  ComposerSelectItem,
  ComposerSelectList,
  ComposerSelectTrigger,
  ComposerSelectValue,
  Icon,
  type IconName,
} from "agentui/native";
import type { JSX } from "nsh";

type Choice = {
  value: string;
  label: string;
  icon?: IconName;
  description?: string;
  detail?: string;
  tone?: "destructive";
  disabled?: boolean;
};

export function WorkspaceChoice(props: {
  title: string;
  items: readonly Choice[];
  value?: string | null;
  valueLabel?: string;
  triggerIcon?: () => JSX.Element;
  disabled?: boolean;
  header?: JSX.Element;
  open?: boolean;
  class?: string;
  field?: boolean;
  chevron?: boolean;
  testID?: string;
  onOpenChange?: (event: { open: boolean }) => void;
  onValueChange: (value: string) => void;
}) {
  const selected = () => props.items.find((item) => item.value === props.value);
  return (
    <ComposerSelect
      value={props.value}
      open={props.open}
      onOpenChange={props.onOpenChange}
      onValueChange={({ value }) => props.onValueChange(value)}
    >
      <ComposerSelectTrigger
        class={props.class}
        field={props.field}
        chevron={props.chevron}
        testID={props.testID}
        accessibilityLabel={
          props.triggerIcon && selected() ? `${props.title}: ${selected()!.label}` : props.title
        }
        disabled={props.disabled}
        destructive={selected()?.tone === "destructive"}
      >
        {props.triggerIcon?.()}
        <If when={selected()?.icon}>
          <Icon name={selected()!.icon!} />
        </If>
        <ComposerSelectValue text={props.valueLabel ?? selected()?.label ?? props.title} />
      </ComposerSelectTrigger>
      <ComposerSelectContent title={props.title} pageHeader={props.header}>
        <ComposerSelectList accessibilityLabel={props.title}>
          <Each of={props.items} key={(item) => item.value}>
            {(item) => (
              <ComposerSelectItem
                value={item().value}
                text={item().label}
                disabled={item().disabled}
                detail={item().detail}
                description={item().description}
                destructive={item().tone === "destructive"}
                icon={item().icon ? <Icon name={item().icon!} /> : undefined}
              />
            )}
          </Each>
        </ComposerSelectList>
      </ComposerSelectContent>
    </ComposerSelect>
  );
}
