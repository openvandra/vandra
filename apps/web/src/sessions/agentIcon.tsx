import { BotIcon, ChatGptIcon, ClaudeIcon, Rocket01Icon } from "@hugeicons/core-free-icons";
import { HugeiconsIcon } from "@hugeicons/react";
import type { Agent } from "@vandra/app";
import { VendorIcon } from "./VendorIcon.tsx";
import { vendorForAgent } from "./vendor.ts";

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

// The marks of the agents Vandra connects; any other gets a robot.
const marks: Record<string, typeof BotIcon> = {
  claude: ClaudeIcon,
  codex: ChatGptIcon,
  pi: PiMark,
  omp: PiMark,
  agy: Rocket01Icon,
  "agy-acp": Rocket01Icon,
};

// agentMark is the icon of an agent's mark, by its id.
export const agentMark = (id: string) => marks[id] ?? BotIcon;

// agentIcon is an agent's mark, by its id: coloured brand SVGs for known
// vendors, monochrome glyphs otherwise.
export const agentIcon = (id: string, className?: string) => {
  const vendor = vendorForAgent(id);
  if (vendor) return <VendorIcon vendor={vendor} {...(className ? { className } : {})} />;
  return (
    <HugeiconsIcon icon={agentMark(id)} strokeWidth={2} {...(className ? { className } : {})} />
  );
};

export const agentName = (agents: Agent[], id: string) =>
  agents.find((a) => a.id === id)?.name || id;
