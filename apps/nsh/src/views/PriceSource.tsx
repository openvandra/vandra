import type { Prices } from "@vandra/app";
import { FieldError } from "agentui/native";
import { signal, View } from "nsh";
import { t } from "./messages.ts";
import { WorkspaceChoice } from "./WorkspaceChoice.tsx";

export function PriceSource(props: {
  prices?: Prices;
  onChange: (source: string) => Promise<void>;
}) {
  const busy = signal(false);
  const error = signal("");
  return (
    <View class="gap-2">
      <WorkspaceChoice
        testID="price-source"
        title={t("prices.label")}
        field
        valueLabel={
          props.prices?.source
            ? `${t("prices.label")} · ${props.prices.source === "models.dev" ? t("prices.withModelsDev") : props.prices.source === "catalog" ? t("prices.catalog") : props.prices.source}`
            : t("prices.label")
        }
        value={props.prices?.source ?? null}
        disabled={busy()}
        items={[
          { value: "catalog", label: t("prices.catalog") },
          { value: "models.dev", label: t("prices.withModelsDev") },
        ]}
        onValueChange={(source) => {
          if (busy()) return;
          busy.set(true);
          error.set("");
          void props
            .onChange(source)
            .catch((err) => error.set(err instanceof Error ? err.message : String(err)))
            .finally(() => busy.set(false));
        }}
      />
      <If when={error() || props.prices?.error}>
        <FieldError>{error() || props.prices?.error}</FieldError>
      </If>
    </View>
  );
}
