import { Spinner } from "@/components/ui/spinner";
import styles from "./BrandMark.module.css";
import { INK, PAPER, umbrella } from "./doodle.ts";

export function BrandMark({
  state = "still",
  size = 48,
  paused = false,
  className = "",
}: {
  state?: "still" | "wait" | "open";
  size?: number;
  paused?: boolean;
  className?: string;
}) {
  if (size < 20) return state === "wait" ? <Spinner /> : null;
  const small = size < 32;
  return (
    <svg
      aria-hidden="true"
      width={size}
      height={size}
      viewBox={small ? "0 0 228 228" : "0 0 240 240"}
      className={`${styles.mark} shrink-0 ${className}`}
      data-state={state}
      data-paused={paused}
    >
      <g className="dark:hidden">
        <Artwork small={small} />
      </g>
      <g className="hidden dark:block">
        <Artwork small={small} reversed />
      </g>
    </svg>
  );
}

function Artwork({ small, reversed = false }: { small: boolean; reversed?: boolean }) {
  const ink = reversed ? PAPER : INK;
  const paper = reversed ? INK : PAPER;
  const u = small ? umbrella(11, 1.5) : umbrella();
  return (
    <g transform={small ? "translate(114 114)" : "translate(120 120)"}>
      <path d={u.outline} fill={paper} />
      {u.panels.map((d) => (
        <path key={d} d={d} fill={ink} />
      ))}
      <path
        d={u.outline}
        fill="none"
        stroke={ink}
        strokeWidth={small ? 12 : 7}
        strokeLinejoin="round"
      />
    </g>
  );
}
