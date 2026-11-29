import { describePage } from "./pageState.ts";

// The last takes' steps, in ms from each one's press, for the page's
// state: where a slow start spends its time.
const kept = 8;
const takes: Record<string, number | string | boolean>[] = [];

describePage("dictation", () => takes);

// timeTake starts timing a take; the returned mark notes a step once, by
// name, and note adds a fact about the take.
export function timeTake(facts: Record<string, string | boolean>) {
  const at = performance.now();
  const take: Record<string, number | string | boolean> = {
    when: new Date().toISOString(),
    ...facts,
  };
  takes.push(take);
  if (takes.length > kept) takes.shift();
  return (step: string) => {
    if (!(step in take)) take[step] = Math.round(performance.now() - at);
  };
}
