import type { BotIcon } from "@hugeicons/core-free-icons";
import type { CSSProperties } from "react";
import styles from "../shared/Doodle.module.css";
import { wobble } from "../shared/doodle.ts";
import { Critter } from "./Critter.tsx";

// OutInTheRain is a device that could not get in: sad, soaked and shivering
// under a cloud.
export function OutInTheRain({ icon, size = 88 }: { icon: typeof BotIcon | "tux"; size?: number }) {
  return (
    <div className="relative mt-16">
      <Rain top={-size * 0.5} to={size * 0.38} width={size} heavy />
      <Cloud size={size} seed={4} />
      <div className={`${styles.shiver} ${styles.soaked}`}>
        <Critter id="here" mood="sad" size={size} icon={icon} />
      </div>
    </div>
  );
}

// Rain falls on one critter: down to its cap, or onto the umbrella it holds.
export function Rain({
  top,
  to,
  width,
  heavy,
}: {
  top: number;
  to: number;
  width: number;
  heavy: boolean;
}) {
  const n = heavy ? 7 : 5;
  return (
    <div
      aria-hidden="true"
      className="pointer-events-none absolute left-1/2 -translate-x-1/2"
      style={{ top, width, height: to - top }}
    >
      {Array.from({ length: n }, (_, i) => (
        <div
          // biome-ignore lint/suspicious/noArrayIndexKey: drops are interchangeable
          key={i}
          className={styles.drop}
          style={
            {
              left: 6 + ((i * 67) % (width - 12)),
              "--h": `${to - top - 10}px`,
              "--dur": `${heavy ? 480 : 620}ms`,
              animationDelay: `${(i * 173) % 600}ms`,
            } as CSSProperties
          }
        />
      ))}
    </div>
  );
}

function Cloud({ size, seed }: { size: number; seed: number }) {
  return (
    <svg
      aria-hidden="true"
      className={`${styles.cloud} pointer-events-none absolute overflow-visible`}
      style={{ top: -size * 0.62, left: size * 0.1 }}
      width={size * 0.8}
      height={size * 0.36}
      viewBox="-40 -18 80 36"
    >
      <path
        d={wobble(
          [
            [-34, 10],
            [-36, -2],
            [-24, -10],
            [-12, -16],
            [4, -16],
            [16, -12],
            [30, -8],
            [36, 4],
            [26, 12],
            [0, 13],
          ],
          seed,
          2,
        )}
        fill="var(--cloud)"
        stroke="var(--ink)"
        strokeWidth={3}
        strokeLinejoin="round"
      />
    </svg>
  );
}
