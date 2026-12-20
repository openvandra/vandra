import { create } from "@bufbuild/protobuf";
import { SessionSchema } from "@vandra/app";
import { expect, it } from "vitest";
import { flowRuns } from "./flowRuns.ts";

it("finds runs on a new device without mistaking ordinary or archived conversations for flows", () => {
  const runs = flowRuns([
    create(SessionSchema, { id: "old", createdMs: 1n, promptFlow: true }),
    create(SessionSchema, { id: "ordinary", createdMs: 3n }),
    create(SessionSchema, { id: "archived", createdMs: 4n, promptFlow: true, unlisted: true }),
    create(SessionSchema, { id: "new", createdMs: 2n, promptFlow: true }),
  ]);
  expect(runs.map((s) => s.id)).toEqual(["new", "old"]);
});
