import type { Remote } from "@openvandra/keywire/state";
import { type AppCommands, decodePrices, PRICES, type Prices } from "@vandra/app";
import { useState } from "react";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { useCollection } from "../node/hooks.ts";
import { formatNumber } from "../shared/format.ts";
import { useMasking } from "../shared/Masked.tsx";
import { privateText } from "../shared/masking.ts";
import { t } from "../shared/messages.ts";
import { relative } from "./PastSessions.tsx";

// usePrices is where the Node reads its prices, as it says.
export function usePrices(client: Remote): Prices | undefined {
  const row = useCollection(client, PRICES)?.find((r) => r.id === PRICES);
  return row ? decodePrices(row.data) : undefined;
}

// pricesLine says where the prices came from and when, or why the last
// read failed.
export function pricesLine(p: Prices | undefined, now = Date.now()): string {
  if (!p) return "";
  // What is read from the web is named as it is.
  const name = p.source;
  if (p.error) return t("prices.failed", { source: name, error: p.error });
  if (p.source === "catalog") return t("prices.fromCatalog", { n: formatNumber(Number(p.models)) });
  if (p.readMs === 0n) return t("prices.reading", { source: name });
  return t("prices.from", {
    source: name,
    when: relative(Number(p.readMs), now),
    n: formatNumber(Number(p.models)),
  });
}

// PriceSource chooses where the Node reads the prices spending is
// estimated with.
export function PriceSource({
  prices,
  commands,
}: {
  prices: Prices | undefined;
  commands: AppCommands;
}) {
  // The sources a Node reads prices from: the catalog built in alone, or
  // with models.dev's prices for the models it does not price.
  const sources = [
    { value: "catalog", label: t("prices.catalog") },
    { value: "models.dev", label: t("prices.withModelsDev") },
  ];
  const masked = useMasking();
  const [error, setError] = useState("");
  return (
    <Select
      items={sources}
      value={prices?.source ?? null}
      onValueChange={(source) => {
        if (!source) return;
        void commands.setPriceSource(source).then((out) => {
          setError(out.accepted ? "" : t("command.rejected", { message: out.message }));
        });
      }}
    >
      <SelectTrigger
        size="sm"
        aria-label={t("prices.label")}
        title={privateText(error || pricesLine(prices), masked) || undefined}
      >
        <span className="text-muted-foreground">{t("prices.label")}</span>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {sources.map((s) => (
          <SelectItem key={s.value} value={s.value}>
            {s.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
}
