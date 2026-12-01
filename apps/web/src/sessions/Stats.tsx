import type { ReactNode } from "react";
import { StatDetail, StatGrid, StatLabel, Stat as StatPart, StatValue } from "@/components/stat";

import { formatNumber } from "../shared/format.ts";

export type Stat = { label: string; value: ReactNode; detail?: ReactNode; title?: string };

// Stats are a page's headline numbers, each with its label and, under it,
// what it is made of.
export function Stats({ stats }: { stats: Stat[] }) {
  return (
    <StatGrid>
      {stats.map((s) => (
        <StatPart key={s.label} title={s.title}>
          <StatLabel>{s.label}</StatLabel>
          <StatValue>
            {typeof s.value === "number" || typeof s.value === "bigint"
              ? formatNumber(s.value)
              : s.value}
          </StatValue>
          {s.detail && <StatDetail>{s.detail}</StatDetail>}
        </StatPart>
      ))}
    </StatGrid>
  );
}
