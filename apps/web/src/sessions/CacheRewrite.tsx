import { useMessages } from "../shared/useMessages.ts";
import { type CacheSum, ratePercent, rewrite } from "./cacheRate.ts";

// CacheRewrite is the share of the prompt cache rewritten in the last
// hour and day, a warning where it is high, muted where too little to
// judge.
export function CacheRewrite({ hour, day }: { hour: CacheSum; day: CacheSum }) {
  const t = useMessages();
  return (
    <>
      {t("cache.hour")} <Rate sum={hour} /> · {t("cache.day")} <Rate sum={day} />
    </>
  );
}

function Rate({ sum }: { sum: CacheSum }) {
  const t = useMessages();
  const r = rewrite(sum);
  if (r.kind === "none") return <span className="text-muted-foreground">—</span>;
  if (r.kind === "little")
    return (
      <span className="text-muted-foreground" title={t("cache.little")}>
        {ratePercent(r.rate)}
      </span>
    );
  return (
    <span className={r.kind === "high" ? "font-medium text-warning" : "text-foreground"}>
      {ratePercent(r.rate)}
    </span>
  );
}
