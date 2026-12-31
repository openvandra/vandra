import { BotIcon, ChatGptIcon, ClaudeIcon, Rocket01Icon } from "@hugeicons/core-free-icons";

// pi's mark is a four by four grid of square pixels, drawn here in one
// colour as the others are:
//
//   x x x .
//   x . x .
//   x x . x
//   x . . x
//
// Each block is inset by half the stroke the icon is drawn with.
const cell = (x: number, y: number, w = 1, h = 1, key = `${x}${y}`) =>
  [
    "rect",
    {
      x: 4 + x * 4.5,
      y: 4 + y * 4.5,
      width: w * 4.5 - 2,
      height: h * 4.5 - 2,
      fill: "currentColor",
      key,
    },
  ] as const;
const PiMark = [
  cell(0, 0, 3, 1),
  cell(0, 1, 1, 3),
  cell(2, 1),
  cell(1, 2),
  cell(3, 2, 1, 2),
] as unknown as typeof BotIcon;

// Herdr: rounded terminal frame enclosing a bold geometric H.
const HerdrMark = [
  ["rect", { x: 3, y: 4, width: 18, height: 16, rx: 3, key: "frame" }],
  ["path", { d: "M8.5 8.5v7M15.5 8.5v7M8.5 12h7", key: "h" }],
] as unknown as typeof BotIcon;

// Rex: circular badge enclosing a bold geometric R, giving a distinct outer
// silhouette and monogram from Herdr at 16x16.
const RexMark = [
  ["circle", { cx: 12, cy: 12, r: 9, key: "ring" }],
  ["path", { d: "M9.5 15.5v-7h3a2 2 0 0 1 0 4h-3m2.5 0 2.5 3", key: "r" }],
] as unknown as typeof BotIcon;

// The marks of the agents Vandra connects; any other gets a robot.
const marks: Record<string, typeof BotIcon> = {
  claude: ClaudeIcon,
  codex: ChatGptIcon,
  pi: PiMark,
  omp: PiMark,
  agy: Rocket01Icon,
  "agy-acp": Rocket01Icon,
  "agy-herdr": HerdrMark,
  herdr: HerdrMark,
  "agy-rex": RexMark,
  rex: RexMark,
};

const HERDR_ID = /(?:^|[-_])herdr(?:$|[-_0-9])/i;
const REX_ID = /(?:^|[-_])rex(?:$|[-_0-9])/i;

// agentMark is the icon of an agent's mark, by its id.
export const agentMark = (id: string) => {
  const exact = marks[id];
  if (exact) return exact;
  if (HERDR_ID.test(id)) return HerdrMark;
  if (REX_ID.test(id)) return RexMark;
  return BotIcon;
};
