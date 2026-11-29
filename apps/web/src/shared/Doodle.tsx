import type { ReactNode } from "react";
import styles from "./Doodle.module.css";
import { roundedRect, umbrella, wobble } from "./doodle.ts";

// The brand's ink and paper, reversed in the dark, and the weather, as the
// CSS variables hand-drawn pieces paint with. Set on a brand moment's root.
export const brandPalette =
  "[--ink:#26231f] [--paper:#f2ebdd] [--cloud:#d9dee4] [--rain:#6f9ac6] [--faint:rgb(38_35_31/0.55)] [--trouble:#b4532a] dark:[--ink:#f2ebdd] dark:[--paper:#26231f] dark:[--cloud:#4b5058] dark:[--faint:rgb(242_235_221/0.55)] dark:[--trouble:#e08a63]";

// DrawnMark is the mark drawing itself in, then boiling: three takes of the
// same lines shown in turn.
export function DrawnMark({ size, drawn }: { size: number; drawn: boolean }) {
  return (
    <svg
      aria-hidden="true"
      width={size}
      height={size}
      viewBox="-125 -125 250 250"
      className={drawn ? styles.boil : ""}
    >
      {[11, 23, 37].map((seed, n) => {
        const u = umbrella(seed);
        return (
          <g key={seed} style={drawn ? undefined : { opacity: n === 0 ? 1 : 0 }}>
            {drawn && <path d={u.outline} fill="var(--paper)" className={styles.fill} />}
            {drawn &&
              u.panels.map((d) => <path key={d} d={d} fill="var(--ink)" className={styles.fill} />)}
            <path
              d={u.outline}
              fill="none"
              stroke="var(--ink)"
              strokeWidth={9}
              strokeLinejoin="round"
              strokeLinecap="round"
              pathLength={1}
              className={styles.draw}
            />
          </g>
        );
      })}
    </svg>
  );
}

// DoodleBox is a paper box drawn by hand around its children. It can draw
// itself in when it appears, and boil while what it holds is still live.
export function DoodleBox({
  width,
  height,
  radius = 18,
  seed = 5,
  draw = false,
  boil = false,
  children,
  className = "",
}: {
  width: number;
  height: number;
  radius?: number;
  seed?: number;
  draw?: boolean;
  boil?: boolean;
  children?: ReactNode;
  className?: string | undefined;
}) {
  const shape = roundedRect(width - 6, height - 6, radius);
  return (
    <div className={`relative ${className}`} style={{ width, height }}>
      <svg
        aria-hidden="true"
        className={`absolute inset-0 overflow-visible ${boil ? styles.boil : ""}`}
        width={width}
        height={height}
        viewBox={`${-width / 2} ${-height / 2} ${width} ${height}`}
      >
        {(boil ? [seed, seed + 13, seed + 29] : [seed]).map((s) => {
          const d = wobble(shape, s, 2.5);
          return (
            <g key={s}>
              <path
                d={d}
                fill="var(--paper)"
                className={draw ? styles.fill : ""}
                style={draw ? { animationDelay: "450ms" } : undefined}
              />
              <path
                d={d}
                fill="none"
                stroke="var(--ink)"
                strokeWidth={3.5}
                strokeLinejoin="round"
                pathLength={draw ? 1 : undefined}
                className={draw ? styles.draw : ""}
              />
            </g>
          );
        })}
      </svg>
      <div className="relative flex h-full w-full items-center justify-center">{children}</div>
    </div>
  );
}

// InkDots are three ink dots bouncing in turn, for something on its way.
export function InkDots({ label }: { label?: string }) {
  return (
    <svg
      role={label ? "img" : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : "true"}
      width={44}
      height={20}
      viewBox="-22 -12 44 20"
      className={`overflow-visible ${styles.dots}`}
    >
      {[-13, 0, 13].map((x, i) => (
        <path
          key={x}
          d={wobble(
            roundedRect(8, 8, 4, 3).map(([px, py]) => [px + x, py]),
            i + 4,
            1,
          )}
          fill="var(--ink)"
        />
      ))}
    </svg>
  );
}

// StepDots are the first launch's steps as hand-drawn dots, those done and
// the current one filled.
export function StepDots({ at, of = 3 }: { at: number; of?: number }) {
  return (
    <div className="flex items-center gap-3" aria-hidden="true">
      {Array.from({ length: of }, (_, i) => (
        <svg
          // biome-ignore lint/suspicious/noArrayIndexKey: the steps are fixed; the current one is drawn anew, so it pops in
          key={`${i}:${i === at}`}
          aria-hidden="true"
          width={14}
          height={14}
          viewBox="-8 -8 16 16"
          className="overflow-visible"
        >
          <path
            d={wobble(roundedRect(12, 12, 6, 3), i + 2, 1.2)}
            fill={i <= at ? "var(--ink)" : "transparent"}
            stroke="var(--ink)"
            strokeWidth={2}
            className={i === at ? styles.pop : ""}
          />
        </svg>
      ))}
    </div>
  );
}

// Tie is the line between one asking and one letting it in: dotted, marching
// while the answer is awaited, then drawn through as one line once let in.
export function Tie({ width, tied, live }: { width: number; tied: boolean; live: boolean }) {
  const end = width - 6;
  return (
    <svg aria-hidden="true" width={width} height={12} viewBox={`0 0 ${width} 12`}>
      {tied ? (
        <path
          d={`M6 6 C ${width * 0.3} 2, ${width * 0.7} 10, ${end} 6`}
          fill="none"
          stroke="var(--ink)"
          strokeWidth={3}
          strokeLinecap="round"
          pathLength={1}
          className={styles.draw}
        />
      ) : (
        <path
          d={`M6 6 H ${end}`}
          stroke="var(--ink)"
          strokeWidth={3}
          strokeDasharray="2 9"
          strokeLinecap="round"
          className={live ? styles.march : ""}
        />
      )}
    </svg>
  );
}
