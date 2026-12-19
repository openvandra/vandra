import { TokenLevel } from "@vandra/app";
import { expect, it } from "vitest";
import integration from "./integration.md?raw";
import user from "./user.md?raw";

it("keeps release links current in both manuals", () => {
  for (const manual of [user, integration]) {
    for (const [, target] of manual.matchAll(/vandra-releases\/releases\/([^\s/)]+)/g))
      expect(target).toBe("latest");
  }
});

it("documents each available token level", () => {
  for (const level of Object.values(TokenLevel)) {
    if (typeof level !== "number" || level === TokenLevel.UNSPECIFIED) continue;
    expect(integration).toMatch(new RegExp(`^\\| ${TokenLevel[level]} +\\|`, "im"));
  }
});
