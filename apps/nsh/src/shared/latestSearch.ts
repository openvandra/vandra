import { titleHas } from "./searchHits.ts";

// searchWait is how long typing pauses before the Node is asked.
const searchWait = 200;

// Answer is what the Node answered to text: out, or the error it failed
// with.
export type Answer<R> = { text: string; out?: R; error?: unknown };

// latestSearch asks for what is typed once typing pauses for wait, and
// shows only the answer to what was typed last: an answer that comes back
// after the text changed, or after stop, is dropped. Empty text asks
// nothing.
export function latestSearch<R>(
  ask: (text: string) => Promise<R>,
  show: (answer: Answer<R>) => void,
  wait = searchWait,
) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let asked = 0;
  return {
    search(text: string) {
      clearTimeout(timer);
      const n = ++asked;
      const query = text.trim();
      if (query === "") return;
      timer = setTimeout(() => {
        ask(query).then(
          (out) => n === asked && show({ text: query, out }),
          (error: unknown) => n === asked && show({ text: query, error }),
        );
      }, wait);
    },
    stop() {
      clearTimeout(timer);
      asked++;
    },
  };
}

// byTitle keeps the items whose titles mention text, all of them for no
// text.
export const byTitle = <T>(items: T[], text: string, title: (item: T) => string): T[] =>
  text.trim() === "" ? items : items.filter((item) => titleHas(title(item), text));
