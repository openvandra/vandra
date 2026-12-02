import type { BotIcon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import styles from "../shared/Doodle.module.css";
import { wobble } from "../shared/doodle.ts";
import { TuxLogo } from "../shared/TuxLogo.tsx";
import { agentMark } from "./agentIcon.tsx";

export type Mood = "looking" | "happy" | "sad" | "asleep";

// Each agent's cap colour; the mark on it is drawn in --cap-mark.
const caps: Record<string, string> = {
  claude: "#D97757",
  codex: "var(--ink)",
  pi: "var(--ink)",
  omp: "var(--ink)",
};

// Critter is an agent drawn as a little creature in a cap of its colour,
// the agent's mark on the front. One asleep is not there: a dashed outline.
export function Critter({
  id,
  mood,
  size,
  umbrella = false,
  icon,
}: {
  // icon is drawn on the cap instead of the agent's mark; "tux" is Linux's.
  icon?: typeof BotIcon | "tux";
  id: string;
  mood: Mood;
  size: number;
  umbrella?: boolean;
}) {
  const body = wobble(
    [
      [-28, 31],
      [-37, 10],
      [-35, -14],
      [-22, -31],
      [0, -36],
      [22, -31],
      [35, -14],
      [37, 10],
      [28, 31],
      [0, 35],
    ],
    id.length * 7,
    2,
  );
  const asleep = mood === "asleep";
  const dash = asleep ? "5 6" : undefined;
  const k = size / 96;
  const line = { fill: "none", stroke: "var(--ink)", strokeLinecap: "round" } as const;
  return (
    <div
      className={`relative ${asleep ? "" : styles.breathe}`}
      // Out of step with each other, so a row of them does not breathe as one.
      style={{ width: size, height: size * 1.06, animationDelay: `-${(id.length * 733) % 3200}ms` }}
    >
      <svg
        aria-hidden="true"
        width={size}
        height={size * 1.06}
        viewBox="-48 -52 96 102"
        className="absolute inset-0 overflow-visible"
      >
        {!asleep && (
          <path
            d={
              umbrella
                ? "M-34 6 q -9 4 -6 13 M 34 2 q 10 -8 6 -22"
                : "M-34 6 q -9 4 -6 13 M 34 6 q 9 4 6 13"
            }
            {...line}
            strokeWidth={4}
          />
        )}
        <path
          d={body}
          fill={asleep ? "transparent" : "var(--paper)"}
          stroke="var(--ink)"
          strokeWidth={4.5}
          strokeLinejoin="round"
          strokeDasharray={asleep ? "6 7" : undefined}
        />
        {!asleep && <path d="M-16 35 q 5 6 10 0 M 6 35 q 5 6 10 0" {...line} strokeWidth={4} />}
        {!asleep && (
          <g fill="#E9A99A" opacity={0.55}>
            <ellipse cx={-21} cy={-2} rx={5} ry={3} />
            <ellipse cx={21} cy={-2} rx={5} ry={3} />
          </g>
        )}
        {mood === "looking" && (
          <>
            <g className={styles.look}>
              <circle cx={-10} cy={-9} r={3.6} fill="var(--ink)" />
              <circle cx={10} cy={-9} r={3.6} fill="var(--ink)" />
              <path d="M-3 -1 q 3 2 6 0" {...line} strokeWidth={2.6} />
            </g>
            <path
              className={styles.dizzy}
              d="M38 -54 m-8 0 a8 5 0 1 0 16 0 a6 4 0 1 0 -12 0 a3 2 0 1 0 6 0"
              {...line}
              strokeWidth={2.5}
            />
          </>
        )}
        {mood === "happy" && (
          <g {...line} strokeWidth={3.2}>
            <path d="M-14 -8 q 4 -5 8 0 M 6 -8 q 4 -5 8 0" />
            <path d="M-5 -1 q 5 5 10 0" />
          </g>
        )}
        {mood === "sad" && (
          <g {...line} strokeWidth={3.2}>
            <path d="M-14 -11 q 4 4 8 1 M 6 -10 q 4 3 8 -1" />
            <path d="M-5 3 q 5 -4 10 0" />
            <path
              className={styles.sweat}
              d="M28 -18 q 4 6 0 9 q -4 -3 0 -9Z"
              fill="#9CC3E6"
              strokeWidth={2}
            />
          </g>
        )}
        {asleep && (
          <g {...line} strokeWidth={3}>
            <path d="M-14 -8 h 8 M 6 -8 h 8" />
            <text
              className={styles.zz}
              x={30}
              y={-46}
              fontSize={13}
              fontWeight={700}
              fill="var(--ink)"
              stroke="none"
            >
              z
            </text>
            <text
              className={styles.zz}
              x={38}
              y={-56}
              fontSize={10}
              fontWeight={700}
              fill="var(--ink)"
              stroke="none"
            >
              z
            </text>
          </g>
        )}
        <g transform="rotate(-6 0 -40)">
          <path
            d="M-31 -30 C -33 -54 -18 -66 0 -66 C 18 -66 33 -54 31 -30 Z"
            fill={asleep ? "transparent" : (caps[id] ?? (icon ? "var(--ink)" : "#C9962E"))}
            stroke="var(--ink)"
            strokeWidth={3.6}
            strokeLinejoin="round"
            strokeDasharray={dash}
          />
          <path
            d="M-34 -30 Q 0 -21 34 -30 Q 35 -24 29 -22 Q 0 -15 -29 -22 Q -35 -24 -34 -30 Z"
            fill={asleep ? "transparent" : "var(--ink)"}
            stroke="var(--ink)"
            strokeWidth={3.2}
            strokeLinejoin="round"
            strokeDasharray={dash}
          />
          {!asleep && <path d="M0 -66 v -4" {...line} strokeWidth={4} />}
        </g>
        {umbrella && (
          // Held up in its raised hand, the canopy over its head.
          <g className={styles.opens} style={{ transformOrigin: "40px -20px" }}>
            <g className={styles.sway} style={{ transformOrigin: "40px -20px" }}>
              <path d="M40 -20 L 8 -84" {...line} strokeWidth={4} />
              <g transform="rotate(-26 8 -84) translate(8 -84)">
                <path d={canopy} fill="var(--paper)" />
                <path
                  d="M0 -42 C -26 -42 -50 -30 -52 0 Q -39 -7 -26 0 C -25 -20 -14 -36 0 -42Z M 0 -42 C 6 -32 8 -14 0 0 Q 13 -7 26 0 C 25 -20 14 -36 0 -42Z"
                  fill="var(--ink)"
                />
                <path d={canopy} {...line} strokeWidth={4} strokeLinejoin="round" />
                <path d="M0 -42 v -7" {...line} strokeWidth={4} />
              </g>
              <circle
                cx={40}
                cy={-20}
                r={5}
                fill="var(--paper)"
                stroke="var(--ink)"
                strokeWidth={3.4}
              />
            </g>
          </g>
        )}
      </svg>
      <div
        className="absolute flex items-center justify-center"
        style={{
          left: size / 2 - 15 * k,
          top: -10 * k,
          width: 30 * k,
          height: 30 * k,
          transform: "rotate(-6deg)",
          color: asleep
            ? "var(--faint)"
            : caps[id] === "var(--ink)" || icon
              ? "var(--paper)"
              : "#FFFDF8",
        }}
      >
        {icon === "tux" ? (
          <TuxLogo width={22 * k} height={22 * k} />
        ) : (
          <HugeiconsIcon icon={icon ?? agentMark(id)} size={26 * k} strokeWidth={2.6} />
        )}
      </div>
    </div>
  );
}

const canopy =
  "M-52 0 C -50 -30 -26 -42 0 -42 C 26 -42 50 -30 52 0 Q 39 -7 26 0 Q 13 -7 0 0 Q -13 -7 -26 0 Q -39 -7 -52 0Z";
