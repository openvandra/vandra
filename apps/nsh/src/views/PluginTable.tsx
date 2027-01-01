import { Button, Input, Text } from "agentui/native";
import { computed, View } from "nsh";
import { pluginLabel, pt } from "./pluginMessages.ts";
import { type TableSpec, tableRows, tableValue } from "./pluginSchema.ts";

export function PluginTable(props: {
  table: TableSpec;
  value: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  const parsed = computed(() => tableRows(props.table, props.value));
  const rows = computed(() => parsed() ?? []);
  const indices = computed(() => rows().map((_, index) => index));
  const update = (next: string[][]) => props.onChange(tableValue(props.table, next));
  const change = (row: number, column: number, value: string) => {
    if (
      value.includes(",") ||
      props.table.columns.slice(column + 1).some((col) => value.includes(col.separator))
    )
      return;
    update(rows().map((cells, i) => (i === row ? cells.with(column, value) : cells)));
  };
  return (
    <View class="w-full min-w-0 gap-3">
      <If when={!parsed()}>
        <Text>{pt("plugins.needsUpdate.config")}</Text>
      </If>
      <Each of={indices()} key={(i) => String(i)}>
        {(index) => (
          <View class="w-full min-w-0 gap-2">
            <Each of={props.table.columns.map((_, i) => i)} key={(i) => String(i)}>
              {(column) => (
                <View class="w-full min-w-0 gap-1">
                  <Text size="xs" tone="muted">
                    {pluginLabel(props.table.columns[column()].title)}
                  </Text>
                  <Input
                    accessibilityLabel={pluginLabel(props.table.columns[column()].title)}
                    disabled={props.disabled}
                    value={rows()[index()]?.[column()] ?? ""}
                    placeholder={props.table.columns[column()].initial}
                    onValueChange={(e) => change(index(), column(), e.value)}
                  />
                </View>
              )}
            </Each>
            <Button
              size="sm"
              variant="ghost"
              disabled={props.disabled}
              onPress={() => update(rows().filter((_, i) => i !== index()))}
            >
              {pt("plugins.settings.remove")}
            </Button>
          </View>
        )}
      </Each>
      <Button
        size="sm"
        variant="outline"
        disabled={props.disabled || !parsed() || rows().length >= props.table.maxRows}
        onPress={() => update([...rows(), props.table.columns.map((col) => col.initial)])}
      >
        {pt("plugins.settings.add")}
      </Button>
    </View>
  );
}
