import { Button, Input, Text } from "agentui/native";
import { computed, View } from "nsh";
import { pt } from "./pluginMessages.ts";

// Keep the plugin draft as the single editable value, including partial rows.
export function AutoCompactRules(props: {
  value: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  const rows = computed(() =>
    props.value
      ? props.value.split(",").map((part, index) => {
          const [key, threshold = ""] = part.trim().split("=");
          const slash = key.indexOf("/");
          return {
            index,
            agent: key.slice(0, slash),
            model: key.slice(slash + 1).trim(),
            threshold: threshold.trim(),
          };
        })
      : [],
  );
  const update = (next: ReturnType<typeof rows>) => {
    props.onChange(next.map((r) => `${r.agent}/${r.model}=${r.threshold}`).join(", "));
  };
  const change = (index: number, field: "agent" | "model" | "threshold", value: string) => {
    if (/[,=]/.test(value) || (field === "agent" && value.includes("/"))) return;
    update(rows().map((row) => (row.index === index ? { ...row, [field]: value } : row)));
  };
  return (
    <View class="w-full min-w-0 gap-3">
      <Each of={rows()} key={(row) => String(row.index)}>
        {(row) => (
          <View class="w-full min-w-0 gap-2">
            <View class="w-full min-w-0 flex-row gap-2">
              <View class="flex-1 min-w-0 gap-1">
                <Text size="xs" tone="muted">
                  {pt("plugins.compact.agent")}
                </Text>
                <Input
                  accessibilityLabel={pt("plugins.compact.agent")}
                  disabled={props.disabled}
                  value={row().agent}
                  placeholder="*"
                  onValueChange={(e) => change(row().index, "agent", e.value)}
                />
              </View>
              <View class="flex-1 min-w-0 gap-1">
                <Text size="xs" tone="muted">
                  {pt("plugins.compact.model")}
                </Text>
                <Input
                  accessibilityLabel={pt("plugins.compact.model")}
                  disabled={props.disabled}
                  value={row().model}
                  placeholder="*"
                  onValueChange={(e) => change(row().index, "model", e.value)}
                />
              </View>
            </View>
            <Text size="xs" tone="muted">
              {pt("plugins.compact.limit")}
            </Text>
            <View class="w-full min-w-0 flex-row items-center gap-2">
              <Input
                class="flex-1 min-w-0"
                accessibilityLabel={pt("plugins.compact.limit")}
                disabled={props.disabled}
                value={row().threshold}
                placeholder="60%"
                onValueChange={(e) => change(row().index, "threshold", e.value)}
              />
              <Button
                size="sm"
                variant="ghost"
                disabled={props.disabled}
                onPress={() => update(rows().filter((r) => r.index !== row().index))}
              >
                {pt("plugins.compact.remove")}
              </Button>
            </View>
          </View>
        )}
      </Each>
      <Button
        size="sm"
        variant="outline"
        disabled={props.disabled || rows().length >= 64}
        onPress={() =>
          update([...rows(), { index: rows().length, agent: "*", model: "*", threshold: "" }])
        }
      >
        {pt("plugins.compact.add")}
      </Button>
    </View>
  );
}
