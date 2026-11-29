import { Bar, BarChart, CartesianGrid, Cell, XAxis, YAxis } from "recharts";
import {
  type ChartConfig,
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
} from "@/components/ui/chart";
import { t } from "../shared/messages.ts";
import { money, type Spent } from "./usage.ts";

const whole = new Intl.NumberFormat();
const dayName = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });

// ceiling rounds a cost up to a clean axis top: 1, 2 or 5 times a power of
// ten.
export function ceiling(n: number): number {
  if (n <= 0) return 1;
  const p = 10 ** Math.floor(Math.log10(n));
  return ([1, 2, 5, 10].find((m) => m * p >= n) ?? 10) * p;
}

// axisMoney formats an axis from nothing to top, halfway between too: in
// dollars, every tick with the digits the half needs, so that none is
// rounded and all read alike.
export function axisMoney(top: number): (n: number) => string {
  const half = top / 2;
  let digits = 0;
  while (digits < 8 && Math.abs(Math.round(half * 10 ** digits) - half * 10 ** digits) > 1e-6)
    digits++;
  if (digits > 0) digits = Math.max(digits, 2);
  const format = new Intl.NumberFormat(undefined, {
    style: "currency",
    currency: "USD",
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  });
  return (n) => format.format(n);
}

const config = { cost: { label: t("usage.cost"), color: "var(--primary)" } } satisfies ChartConfig;

// DayChart is what each of the last days cost, one bar a day, today's in
// the accent and the rest in grey; a table says the same to a screen reader.
export function DayChart({ days }: { days: { day: number; spent: Spent }[] }) {
  const top = ceiling(Math.max(...days.map((d) => d.spent.cost)));
  const data = days.map((d, i) => ({
    day: dayName.format(d.day),
    cost: d.spent.cost,
    requests: d.spent.requests,
    today: i === days.length - 1,
  }));
  return (
    <>
      <ChartContainer
        config={config}
        className="aspect-auto h-72 w-full"
        role="img"
        aria-label={t("usage.perDay")}
      >
        <BarChart accessibilityLayer data={data} margin={{ top: 8, left: 0, right: 16 }}>
          <CartesianGrid vertical={false} />
          <XAxis dataKey="day" tickLine={false} axisLine={false} tickMargin={8} interval={6} />
          <YAxis
            width="auto"
            domain={[0, top]}
            ticks={[0, top / 2, top]}
            tickLine={false}
            axisLine={false}
            tickFormatter={axisMoney(top)}
          />
          <ChartTooltip
            content={
              <ChartTooltipContent
                labelFormatter={(_, payload) => {
                  const row = payload[0]?.payload as (typeof data)[number];
                  return t("usage.dayLabel", {
                    day: row.day,
                    requests: whole.format(row.requests),
                  });
                }}
                formatter={(value) => (
                  <>
                    <span className="text-muted-foreground">{config.cost.label}</span>
                    <span className="ms-auto font-medium font-mono text-foreground tabular-nums">
                      {money(value as number)}
                    </span>
                  </>
                )}
              />
            }
          />
          <Bar dataKey="cost" radius={[4, 4, 0, 0]}>
            {data.map((d) => (
              <Cell
                key={d.day}
                fill={d.today ? "var(--color-cost)" : "var(--muted-foreground)"}
                fillOpacity={d.today ? 1 : 0.3}
              />
            ))}
          </Bar>
        </BarChart>
      </ChartContainer>
      {/* The same, read out: the chart is for the eye. In a box, as a table
          grows past sr-only's 1px to its rows and out of the page. */}
      <div className="sr-only">
        <table>
          <caption>{t("usage.perDay")}</caption>
          <tbody>
            {data.map((d) => (
              <tr key={d.day}>
                <td>
                  {t("usage.dayTip", {
                    day: d.day,
                    cost: money(d.cost),
                    requests: whole.format(d.requests),
                  })}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
