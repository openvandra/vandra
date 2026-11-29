import type { AgentTurnPart } from "@/components/agent-turn";
import { duration } from "./turns.ts";

// timedSteers is parts with each steer's time: when it was sent (at, by
// part id), how long the work before it took, since the turn or the steer
// before began, and how long the work after it took, until the next steer
// or the turn's end; none where a time is not known, or the work still
// goes on.
export function timedSteers(
  parts: AgentTurnPart[],
  at: ReadonlyMap<string, number>,
  startedMs: number | undefined,
  endedMs: number | undefined,
): AgentTurnPart[] {
  const steers = parts.filter((p) => p.type === "steer").map((p) => at.get(p.id));
  if (steers.length === 0) return parts;
  const span = (from: number | undefined, to: number | undefined) =>
    from !== undefined && to !== undefined && to >= from ? duration(to - from) : undefined;
  let index = 0;
  return parts.map((part) => {
    if (part.type !== "steer") return part;
    const sent = steers[index];
    const before = index === 0 ? startedMs : steers[index - 1];
    const next = index + 1 < steers.length ? steers[index + 1] : endedMs;
    index++;
    const after = span(sent, next);
    const until = span(before, sent);
    return {
      ...part,
      ...(sent !== undefined ? { startedAt: sent } : {}),
      ...(after ? { duration: after } : {}),
      ...(until ? { before: until } : {}),
    };
  });
}
