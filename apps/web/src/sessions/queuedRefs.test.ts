import { sessionUri } from "@vandra/app";
import { describe, expect, it } from "vitest";
import { queuedRefs } from "./queuedRefs.ts";

const tag = (title: string, session: string) =>
  `<vandra-ref uri="${sessionUri(new Uint8Array(32), "0123456789abcdef0123456789abcdef", session)}" title="${title}" agent="claude"/>`;

describe("queuedRefs", () => {
  it("shows a mention by its name and gives an edit its tags back", () => {
    const one = tag("design", "eirsijjge4ucskrlfqws4lzqge");
    const two = tag("review", "mfrggzdfmztwq2lknnwg23tpoa");
    const q = queuedRefs(`read ${one} and ${two} first`);
    expect(q.shown).toBe("read @design and @review first");
    expect(q.restore("now read @design and @review, then reply")).toBe(
      `now read ${one} and ${two}, then reply`,
    );
  });

  it("drops a mention whose name the edit took out", () => {
    const one = tag("design", "eirsijjge4ucskrlfqws4lzqge");
    expect(queuedRefs(`see ${one}`).restore("see nothing")).toBe("see nothing");
  });

  it("leaves text without mentions as it is", () => {
    const q = queuedRefs("plain <b>text</b>");
    expect(q.shown).toBe("plain <b>text</b>");
    expect(q.restore("edited")).toBe("edited");
  });
});
