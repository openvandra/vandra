import { expect, it } from "vitest";
import type { Unsent } from "../node/keptCommands.ts";
import { pendingUnsent, shownUnsent } from "./unsent.ts";

const u = (id: string, more: Partial<Unsent> = {}): Unsent => ({
  id,
  session: "s",
  text: id,
  attachments: [],
  waiting: [],
  atMs: 0,
  stale: false,
  ...more,
});

it("shows a message on its way in the conversation, and one waiting on the reader apart", () => {
  const all = [
    u("going"),
    u("old", { stale: true }),
    u("refused", { rejected: "no" }),
    u("other", { session: "t" }),
  ];
  expect(pendingUnsent(all, "s").map((x) => x.id)).toEqual(["going"]);
  expect(shownUnsent(all, "s").map((x) => x.id)).toEqual(["old", "refused"]);
});
