import { parseRefs } from "@vandra/app";

// QueuedRefs is a queued message as its row shows it, in plain text: each
// mention as "@" and its name. restore gives a row's edited text its
// mentions back, each where its name still is, in order; a name the
// edit took out takes its mention with it.
export interface QueuedRefs {
  shown: string;
  restore: (edited: string) => string;
}

export function queuedRefs(text: string): QueuedRefs {
  const parts = parseRefs(text);
  const refs: { label: string; source: string }[] = [];
  const shown = parts
    .map((part) => {
      if (!part.tag) return part.source;
      const a = part.tag.attrs;
      const label = `@${a.title || a.project || a.node || a.agent || "…"}`;
      refs.push({ label, source: part.source });
      return label;
    })
    .join("");
  return {
    shown,
    restore: (edited) => {
      let out = "";
      let rest = edited;
      for (const { label, source } of refs) {
        const at = rest.indexOf(label);
        if (at < 0) continue;
        out += rest.slice(0, at) + source;
        rest = rest.slice(at + label.length);
      }
      return out + rest;
    },
  };
}
