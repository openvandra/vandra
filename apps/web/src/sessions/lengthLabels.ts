import { t } from "../shared/messages.ts";

/** How long a folded text is: Clamp's `lines` and `words` labels. */
export const lengthLabels = {
  lines: (lines: number) =>
    t(lines === 1 ? "markdown.line" : "markdown.lines", { n: String(lines) }),
  words: (words: number) => t(words === 1 ? "message.word" : "message.words", { n: String(words) }),
};
